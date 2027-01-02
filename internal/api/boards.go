package api

import (
	"cmp"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"time"

	"github.com/haroon218/call-b/internal/hours"
	"github.com/jackc/pgx/v5"
)

// Leaderboards: teams collect points for what the company finds important.

type boardPoint struct {
	What   string  `json:"what"`
	Points float64 `json:"points"`
}

type boardThing struct {
	Key, Label, One, Module string
	SQL                     string // user, number; $1 and $2 are the time
}

// boardThings is what can give points.
var boardThings = []boardThing{
	{"calls_answered", "Calls answered", "call answered", "calls|dialer", "SELECT agent_id,count(*)::float8 FROM calls WHERE direction='inbound' AND connected_at IS NOT NULL AND agent_id IS NOT NULL AND started_at>=$1 AND started_at<$2 GROUP BY 1"},
	{"calls_made", "Calls made and answered", "call that a customer answered", "calls|dialer", "SELECT agent_id,count(*)::float8 FROM calls WHERE direction='outbound' AND connected_at IS NOT NULL AND agent_id IS NOT NULL AND started_at>=$1 AND started_at<$2 GROUP BY 1"},
	{"talk_minutes", "Minutes on the phone", "minute on the phone", "calls|dialer", "SELECT agent_id,(sum(talk_seconds)/60)::float8 FROM calls WHERE agent_id IS NOT NULL AND direction<>'internal' AND started_at>=$1 AND started_at<$2 GROUP BY 1"},
	{"callbacks_done", "Callbacks done", "callback done", "calls|dialer", "SELECT user_id,count(*)::float8 FROM callbacks WHERE user_id IS NOT NULL AND done_at>=$1 AND done_at<$2 GROUP BY 1"},
	{"good_scores", "Calls with a good score", "call that reaches the goal of the scorecard", "reports", "SELECT agent_id,count(*)::float8 FROM qa_reviews WHERE agent_id IS NOT NULL AND score>=target AND state<>'disputed' AND created_at>=$1 AND created_at<$2 GROUP BY 1"},
	{"low_scores", "Calls with a low score", "call below the goal of the scorecard", "reports", "SELECT agent_id,count(*)::float8 FROM qa_reviews WHERE agent_id IS NOT NULL AND score<target AND state<>'disputed' AND created_at>=$1 AND created_at<$2 GROUP BY 1"},
	{"happy_calls", "Calls with a happy customer", "happy customer on the phone", speechMod, "SELECT t.user_id,count(*)::float8 FROM call_texts t JOIN calls c ON c.id=t.call_id WHERE t.user_id IS NOT NULL AND t.mood='happy' AND c.started_at>=$1 AND c.started_at<$2 GROUP BY 1"},
	{"shifts_in_time", "Shifts begun in time", "shift begun in time", "calls|dialer", `SELECT x.user_id,count(*)::float8 FROM shifts x LEFT JOIN plan_setup p ON p.company_id=x.company_id WHERE NOT x.draft AND x.user_id IS NOT NULL AND x.starts_at>=$1 AND x.starts_at<least($2,now()) AND EXISTS (SELECT 1 FROM agent_state_log g WHERE g.user_id=x.user_id AND g.state<>'offline' AND g.started_at<=x.starts_at+coalesce(p.late_min,5)*interval '1 minute' AND coalesce(g.ended_at,now())>x.starts_at) GROUP BY 1`},
	{"chats_answered", "Chats answered", "customer answered in chat", chatMod, "SELECT user_id,count(DISTINCT conversation_id)::float8 FROM messages WHERE direction='out' AND user_id IS NOT NULL AND created_at>=$1 AND created_at<$2 GROUP BY 1"},
	{"chat_stars", "Chats with 4 or 5 stars", "chat with 4 or 5 stars", chatMod, "SELECT assignee_id,count(*)::float8 FROM conversations WHERE assignee_id IS NOT NULL AND rating>=4 AND rated_at>=$1 AND rated_at<$2 GROUP BY 1"},
	{"tickets_solved", "Tickets solved", "ticket solved", "crm", "SELECT assignee_id,count(*)::float8 FROM tickets WHERE assignee_id IS NOT NULL AND merged_into IS NULL AND status='resolved' AND resolved_at>=$1 AND resolved_at<$2 GROUP BY 1"},
	{"ticket_stars", "Tickets with 4 or 5 stars", "ticket with 4 or 5 stars", "crm", "SELECT assignee_id,count(*)::float8 FROM tickets WHERE assignee_id IS NOT NULL AND rating>=4 AND rated_at>=$1 AND rated_at<$2 GROUP BY 1"},
	{"deals_won", "Deals won", "deal won", "crm", "SELECT d.owner_id,count(*)::float8 FROM deals d JOIN stages s ON s.id=d.stage_id AND s.kind='won' WHERE d.owner_id IS NOT NULL AND d.closed_at>=$1 AND d.closed_at<$2 GROUP BY 1"},
	{"won_amount", "Sales in thousands", "thousand sold", "crm", "SELECT d.owner_id,(sum(" + atHome("d") + ")/1000)::float8 FROM deals d JOIN stages s ON s.id=d.stage_id AND s.kind='won' WHERE d.owner_id IS NOT NULL AND d.closed_at>=$1 AND d.closed_at<$2 GROUP BY 1"},
	{"project_hours", "Hours in projects", "hour in projects", "crm", "SELECT user_id,(sum(seconds)/3600.0)::float8 FROM project_hours WHERE user_id IS NOT NULL AND seconds IS NOT NULL AND started_at>=$1 AND started_at<$2 GROUP BY 1"},
	{"visits_done", "Visits made", "visit made", "crm", "SELECT user_id,count(*)::float8 FROM field_visits WHERE status='done' AND user_id IS NOT NULL AND out_at>=$1 AND out_at<$2 GROUP BY 1"},
	{"meetings_held", "Meetings held", "meeting held", "crm", "SELECT user_id,count(*)::float8 FROM meetings WHERE status='held' AND kind<>'busy' AND starts_at>=$1 AND starts_at<$2 GROUP BY 1"},
	{"practice_passed", "Practices passed", "practice passed", drillMod, "SELECT user_id,count(*)::float8 FROM practice_talks WHERE passed AND created_at>=$1 AND created_at<$2 GROUP BY 1"},
	{"tasks_done", "Tasks done", "task done", "crm", "SELECT assignee_id,count(*)::float8 FROM tasks WHERE assignee_id IS NOT NULL AND done_at>=$1 AND done_at<$2 GROUP BY 1"},
}

func boardThingOf(key string) *boardThing {
	for i := range boardThings {
		if boardThings[i].Key == key {
			return &boardThings[i]
		}
	}
	return nil
}

func boardResources() {
	define(&Resource{Name: "boards", Label: "Leaderboards", One: "leaderboard", Table: "boards", View: "settings.edit", Edit: "settings.edit", Order: "t.id", Empty: "Add a leaderboard, and choose what gives points.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("points", "What gives points", "json").D([]any{}).H("Mix speed with quality. Points below zero take something away."), f("period", "Starts again every", "enum").E("day", "week", "month", "dates").D("week").L(),
			f("starts_on", "First day", "date").When("period=dates"), f("ends_on", "Last day", "date").When("period=dates"), f("people", "Who takes part", "ints").To("users").H("Leave it empty for everybody."),
			f("goal", "Goal of the whole team (points)", "num").D(0).B(0, 1e9).H("0 is without a goal."), f("show", "What people see", "enum").E("all", "top", "own").D("all").L(), f("prize", "Prize", "text").L(), f("active", "In use", "bool").D(true).L()},
		Before: func(h *hook) error {
			h.together("boards", "period", "starts_on", "ends_on")
			if h.str("period") == "dates" {
				if h.str("starts_on") == "" || h.str("ends_on") == "" {
					return badField("starts_on", "Choose the first and the last day.")
				}
				if h.str("ends_on") < h.str("starts_on") {
					return badField("ends_on", "The last day is before the first.")
				}
			}
			v, ok := h.Vals["points"].(string)
			if !ok {
				if h.New {
					return badField("points", "Choose at least one thing that gives points.")
				}
				return nil
			}
			var l []boardPoint
			if json.Unmarshal([]byte(v), &l) != nil {
				return badField("points", "The points are not in the right format.")
			}
			if len(l) == 0 || len(l) > 12 {
				return badField("points", "Choose between one and 12 things that give points.")
			}
			for i, p := range l {
				t := boardThingOf(p.What)
				if t == nil || !h.ID.moduleOn(t.Module) {
					return badField("points", "Choose what gives points from the list.")
				}
				if p.Points == 0 || math.Abs(p.Points) > 10000 {
					return badField("points", t.Label+" needs points between -10,000 and 10,000, not zero.")
				}
				if slices.ContainsFunc(l[:i], func(o boardPoint) bool { return o.What == p.What }) {
					return badField("points", t.Label+" is there twice.")
				}
			}
			return nil
		}})
}

type boardRow struct {
	User   int64              `json:"user_id"`
	Name   string             `json:"name"`
	Rank   int                `json:"rank"`
	Points float64            `json:"points"`
	Before *float64           `json:"before"` // in the time before, for the own best
	Parts  map[string]float64 `json:"parts"`
}

// boardTime is the time that counts. back goes into the past.
func boardTime(period, first, last string, back int, now time.Time) (a, b time.Time) {
	loc := now.Location()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	switch period {
	case "day":
		return day.AddDate(0, 0, -back), day.AddDate(0, 0, 1-back)
	case "week":
		m := day.AddDate(0, 0, -(int(day.Weekday())+6)%7-7*back)
		return m, m.AddDate(0, 0, 7)
	case "month":
		m := time.Date(now.Year(), now.Month()-time.Month(back), 1, 0, 0, 0, 0, loc)
		return m, m.AddDate(0, 1, 0)
	}
	a, _ = time.ParseInLocation("2006-01-02", first, loc)
	b, _ = time.ParseInLocation("2006-01-02", last, loc)
	return a, b.AddDate(0, 0, 1)
}

func boardCount(ctx context.Context, tx pgx.Tx, id *Ident, points []boardPoint, people []int64, a, b time.Time) (map[int64]*boardRow, error) {
	out := map[int64]*boardRow{}
	rows, err := tx.Query(ctx, "SELECT id,name FROM users WHERE status='active' AND client_id IS NULL AND (cardinality($1::bigint[])=0 OR id=ANY($1))", append([]int64{}, people...))
	if err != nil {
		return nil, err
	}
	var u int64
	var name string
	if _, err = pgx.ForEachRow(rows, []any{&u, &name}, func() error { out[u] = &boardRow{User: u, Name: name, Parts: map[string]float64{}}; return nil }); err != nil {
		return nil, err
	}
	for _, p := range points {
		t := boardThingOf(p.What)
		if t == nil || !id.moduleOn(t.Module) {
			continue
		}
		if rows, err = tx.Query(ctx, t.SQL, a, b); err != nil {
			return nil, err
		}
		var n float64
		if _, err = pgx.ForEachRow(rows, []any{&u, &n}, func() error {
			if r := out[u]; r != nil && n != 0 {
				r.Parts[p.What] = math.Round(n*10) / 10
				r.Points += n * p.Points
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Server) boards(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	now := time.Now().In(hours.Zone(s.zone(ctx, id.Company)))
	back := int(min(24, max(0, atoi(r.URL.Query().Get("back")))))
	lead := id.Can("reports.view") || id.Can("settings.edit") // they see all names
	list := []M{}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT id,name,period,coalesce(to_char(starts_on,'YYYY-MM-DD'),''),coalesce(to_char(ends_on,'YYYY-MM-DD'),''),points,people,goal::float8,show,prize FROM boards WHERE active AND ($1 OR cardinality(people)=0 OR $2=ANY(people)) ORDER BY id LIMIT 20", lead, id.User)
		if err != nil {
			return err
		}
		type board struct {
			ID                        int64
			Name, Period, First, Last string
			Points                    []boardPoint
			People                    []int64
			Goal                      float64
			Show, Prize               string
		}
		bs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[board])
		if err != nil {
			return err
		}
		for _, b := range bs {
			k := back
			if b.Period == "dates" {
				k = 0
			}
			from, to := boardTime(b.Period, b.First, b.Last, k, now)
			got, err := boardCount(ctx, tx, id, b.Points, b.People, from, to)
			if err != nil {
				return err
			}
			before := map[int64]*boardRow{}
			if b.Period != "dates" {
				x, y := boardTime(b.Period, "", "", k+1, now)
				if k == 0 { // the same part of the time before, to be fair
					if part := x.Add(now.Sub(from)); part.Before(y) {
						y = part
					}
				}
				if before, err = boardCount(ctx, tx, id, b.Points, b.People, x, y); err != nil {
					return err
				}
			}
			all, total := []*boardRow{}, 0.0
			for u, x := range got {
				x.Points = math.Round(x.Points*10) / 10
				total += x.Points
				if o := before[u]; o != nil {
					v := math.Round(o.Points*10) / 10
					x.Before = &v
				}
				if len(x.Parts) > 0 || len(b.People) > 0 || u == id.User && !lead {
					all = append(all, x)
				}
			}
			slices.SortFunc(all, func(x, y *boardRow) int { return cmp.Or(cmp.Compare(y.Points, x.Points), cmp.Compare(x.Name, y.Name)) })
			for i, x := range all {
				if x.Rank = i + 1; i > 0 && all[i-1].Points == x.Points {
					x.Rank = all[i-1].Rank
				}
			}
			n := len(all)
			if !lead && b.Show != "all" {
				all = slices.DeleteFunc(all, func(x *boardRow) bool { return x.User != id.User && !(b.Show == "top" && x.Rank <= 3) })
			}
			what := []M{}
			for _, p := range b.Points {
				if t := boardThingOf(p.What); t != nil && id.moduleOn(t.Module) {
					what = append(what, M{"what": p.What, "label": t.Label, "one": t.One, "points": p.Points})
				}
			}
			list = append(list, M{"id": b.ID, "name": b.Name, "period": b.Period, "from": from, "to": to, "goal": b.Goal, "total": math.Round(total*10) / 10, "show": b.Show, "prize": b.Prize, "points": what, "rows": all, "people": n})
		}
		return nil
	})
	return M{"rows": list, "me": id.User, "back": back}, err
}

func (s *Server) boardRoutes() {
	s.handle("GET /api/boards", "", s.boards)
	s.handle("GET /api/board-things", "settings.edit", func(r *http.Request, id *Ident) (any, error) {
		l := []M{}
		for _, t := range boardThings {
			if id.moduleOn(t.Module) {
				l = append(l, M{"key": t.Key, "label": t.Label, "one": t.One})
			}
		}
		return M{"rows": l}, nil
	})
}
