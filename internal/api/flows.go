package api

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/jackc/pgx/v5"
)

// refCheck makes sure that everything a flow points to belongs to this company.
func refCheck(ctx context.Context, tx pgx.Tx, g *flow.Graph) []flow.Problem {
	out := []flow.Problem{}
	for _, n := range g.Nodes {
		var d flow.Data
		json.Unmarshal(n.Data, &d)
		for _, x := range []struct {
			id        int64
			table, is string
		}{{d.Audio, "audio_files", "recording"}, {d.Schedule, "schedules", "schedule"}, {d.Queue, "queues", "queue"}, {d.Extension, "extensions", "extension"}, {d.Group, "ring_groups", "ring group"}, {d.Template, "wa_templates", "template"}, {d.Flow, "flows", "call flow"}, {d.Agent, "ai_agents", "phone agent"}} {
			if x.id == 0 {
				continue
			}
			var ok bool
			if tx.QueryRow(ctx, "SELECT true FROM "+x.table+" WHERE id=$1"+map[string]string{"papers": " AND template"}[x.table], x.id).Scan(&ok); !ok {
				out = append(out, flow.Problem{Node: n.ID, Message: "The " + x.is + " you chose no longer exists."})
			}
		}
		if d := n.Settings(); n.Type == "workflow" && d.Auto != 0 {
			var on bool
			if tx.QueryRow(ctx, "SELECT enabled FROM automations WHERE id=$1", d.Auto).Scan(&on) != nil || !on {
				out = append(out, flow.Problem{Node: n.ID, Message: "The workflow does not exist any more, or it is off."})
			}
		}
		if n.Type == "crm" {
			if m := actionProblem(ctx, tx, d.Action); m != "" {
				out = append(out, flow.Problem{Node: n.ID, Message: m})
			}
		}
	}
	return out
}

// actionProblem says what is missing in one action.
func actionProblem(ctx context.Context, tx pgx.Tx, raw json.RawMessage) string {
	var a action
	if json.Unmarshal(raw, &a) != nil || !slices.Contains(automationActions, a.Type) {
		return "Choose what to do."
	}
	if err := a.mailProblem(); err != nil {
		return err.Error()
	}
	text := strings.TrimSpace(a.Text) != ""
	for _, x := range []struct {
		typ, table, is string
		id             int64
	}{{"add_to_campaign", "campaigns", "campaign", a.Campaign}, {"send_template", "wa_templates", "template", a.Template}, {"start_sequence", "sequences", "message series", a.Sequence}, {"send_document", "papers", "document template", a.Paper}} {
		if a.Type != x.typ {
			continue
		}
		var ok bool
		if x.id != 0 {
			tx.QueryRow(ctx, "SELECT true FROM "+x.table+" WHERE id=$1"+map[string]string{"papers": " AND template"}[x.table], x.id).Scan(&ok)
		}
		if !ok {
			return "Choose a " + x.is + "."
		}
	}
	switch {
	case a.Type == "add_tag" && !text:
		return "Write the tag."
	case a.Type == "notify" && !text:
		return "Write the message."
	case a.Type == "team_chat" && (!text || a.Room == 0):
		return "Choose a room and write the message."
	case a.Type == "set_stage" && !slices.Contains(resources["contacts"].field("status").Enum, a.Stage):
		return "Choose a stage."
	}
	return ""
}

func (s *Server) flowCheck(r *http.Request, id *Ident) (any, error) {
	var g flow.Graph
	if err := body(r, &g); err != nil {
		return nil, err
	}
	ps := g.Check()
	err := s.tenant(r, id, func(tx pgx.Tx) error { ps = append(ps, refCheck(r.Context(), tx, &g)...); return nil })
	return M{"problems": ps, "hints": g.Hints()}, err
}

func (s *Server) flowPublish(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Anyway bool `json:"anyway"` // although kept tests go another way now
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if !in.Anyway {
		var g flow.Graph
		s.DB.Sys.QueryRow(r.Context(), "SELECT draft FROM flows WHERE id=$1 AND company_id=$2", n, id.Company).Scan(&g)
		if len(g.Check()) == 0 {
			ctx, stop := context.WithTimeout(r.Context(), 40*time.Second)
			l, bad, err := s.runTests(ctx, id, n, &g)
			stop()
			if err == nil && bad > 0 {
				return M{"version": 0, "problems": []any{}, "tests": l, "failed": bad}, nil
			}
		}
	}
	var ver int
	var ps []flow.Problem
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		var raw json.RawMessage
		if err := tx.QueryRow(ctx, "SELECT draft FROM flows WHERE id=$1 FOR UPDATE", n).Scan(&raw); err != nil {
			return err
		}
		var g flow.Graph
		if err := json.Unmarshal(raw, &g); err != nil {
			return bad("The flow is not valid.")
		}
		if ps = append(g.Check(), refCheck(ctx, tx, &g)...); len(ps) > 0 {
			return nil
		}
		if err := tx.QueryRow(ctx, "UPDATE flows SET published=draft, version=version+1, published_at=now() WHERE id=$1 RETURNING version", n).Scan(&ver); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO flow_versions(company_id,flow_id,version,graph,user_id) VALUES($1,$2,$3,$4,$5)", id.Company, n, ver, raw, id.User)
		return err
	})
	if err == nil && len(ps) == 0 {
		s.audit(r, id, "published", "flows", n, M{"version": ver})
	}
	return M{"version": ver, "problems": ps}, err
}

func (s *Server) flowVersions(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var out json.RawMessage
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out, err = db.List(r.Context(), tx, "SELECT v.version,v.graph,v.created_at,(SELECT name FROM users u WHERE u.id=v.user_id) AS by FROM flow_versions v WHERE v.flow_id=$1 ORDER BY v.version DESC LIMIT 30", n)
		return
	})
	return out, err
}

// CompanySettings
func (s *Server) settingsSave(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Name, Timezone string
		CountryCode    string         `json:"country_code"`
		Settings       map[string]any `json:"settings"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Name) == "" {
		return nil, badField("name", "Name is required.")
	}
	if _, err := time.LoadLocation(in.Timezone); err != nil || in.Timezone == "" {
		return nil, badField("timezone", "Use a time zone such as Asia/Karachi.")
	}
	if c, ok := in.Settings["currency"].(string); ok && c != "" && !regexp.MustCompile("^[A-Z]{3}$").MatchString(c) {
		return nil, badField("currency", "Use the three letters of the currency, such as PKR.")
	}
	st, _ := json.Marshal(in.Settings)
	if in.Settings == nil {
		st = []byte("{}")
	}
	if len(st) > 20000 {
		return nil, bad("The settings are too large.")
	}
	_, err := s.DB.Sys.Exec(r.Context(), "UPDATE companies SET name=$2,timezone=$3,country_code=$4,settings=settings||$5,start_done=array_append(array_remove(start_done,'company'),'company') WHERE id=$1", id.Company, in.Name, in.Timezone, digitsOnly.ReplaceAllString(in.CountryCode, ""), st)
	if err == nil {
		s.audit(r, id, "changed", "settings", id.Company, nil)
		s.changed("companies", id.Company)
	}
	return nil, err
}
