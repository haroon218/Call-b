package api

import (
	"context"
	_ "embed"
	"encoding/json"
	"slices"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

//go:embed seedworkflows.json
var workflowSeeds []byte

// seedWorkflows draws three workflows and three chat flows for the demo company, with the runs of the last weeks. They are off: a demo sends nothing by itself.
func seedWorkflows(ctx context.Context, d *db.DB, co int64) error {
	var l []struct {
		Name, About, Event, Match           string
		Conditions, Graph, Actions, Trigger json.RawMessage
	}
	if err := json.Unmarshal(workflowSeeds, &l); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		var queue, service, page int64
		tx.QueryRow(ctx, "SELECT id FROM queues WHERE company_id=$1 AND name='Sales'", co).Scan(&queue)
		tx.QueryRow(ctx, "SELECT id FROM chat_services WHERE company_id=$1 AND kind='order' ORDER BY id LIMIT 1", co).Scan(&service)
		tx.QueryRow(ctx, "SELECT id FROM booking_pages WHERE company_id=$1 ORDER BY id LIMIT 1", co).Scan(&page)
		rows, err := tx.Query(ctx, "SELECT id,name FROM contacts WHERE company_id=$1 ORDER BY id LIMIT 40", co)
		if err != nil {
			return err
		}
		type who struct {
			ID   int64
			Name string
		}
		people, err := pgx.CollectRows(rows, pgx.RowToStructByPos[who])
		if err != nil || len(people) == 0 {
			return err
		}
		for k, w := range l {
			var g autoGraph
			if err := json.Unmarshal(w.Graph, &g); err != nil {
				return err
			}
			for i := range g.Nodes {
				x := &g.Nodes[i].Data
				switch g.Nodes[i].Type {
				case "to_queue":
					x.Queue = queue
				case "ask_call":
					x.Queue = queue
				case "book":
					x.Page = page
				case "make_order", "choose_products", "ask_details":
					x.Service = service
				}
			}
			graph, _ := json.Marshal(g)
			actions, _ := json.Marshal(g.steps())
			prog, _ := json.Marshal(g.compile())
			many := []int{34, 21, 27, 38, 16, 24}[k%6]
			var id int64
			if err := tx.QueryRow(ctx, `INSERT INTO automations(company_id,name,about,event,match,conditions,graph,actions,enabled,version,runs,trigger,position,last_run_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,false,1,$9,$10,$11,now()-interval '5 hours') RETURNING id`,
				co, w.Name, w.About, w.Event, first(w.Match, "all"), w.Conditions, graph, actions, many, first(string(w.Trigger), "{}"), k).Scan(&id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO automation_versions(company_id,automation_id,version,graph,start,at) SELECT company_id,id,1,graph,jsonb_build_object('event',event,'entity',entity,'trigger',trigger,'match',match,'conditions',conditions,'once',once),now()-interval '22 days' FROM automations WHERE id=$1`, id); err != nil {
				return err
			}
			for n := range many {
				vars := M{}
				at := time.Now().Add(-time.Duration(5+n*17) * time.Hour)
				p := people[(n*7+k)%len(people)]
				vars["name"] = p.Name
				log, box, step := []M{}, "start", 0
				for range 12 {
					var ports []string
					for _, x := range g.Nodes {
						if x.ID == box {
							if ports = x.Data.ports(); box == "start" {
								ports = []string{"ok"}
							}
							if box != "start" {
								log = append(log, M{"at": at.UTC(), "p": x.ID, "type": x.Type, "ok": true, "text": "", "o": "ok"})
							}
						}
					}
					if len(ports) == 0 {
						break
					}
					step++
					port := ports[[]int{0, 0, 1, 0, len(ports) - 2, 0, 1, 2, len(ports) - 2, 0}[(n*3+step*5)%10]%max(len(ports), 1)]
					if ports[0] == "ok" {
						port = "ok"
					}
					if w.Event == "chat" && box != "start" { // people answer one of the ways, or stop now and then
						var ways []autoWay
						asks := false
						for _, n := range g.Nodes {
							if n.ID == box {
								ways, asks = n.Data.Ways, n.Type == "ask_chat" || slices.Contains(dialogSteps, n.Type)
							}
						}
						switch h := n*7 + step*5 + k; {
						case asks && h%9 == 4:
							port = "late"
						case asks && h%13 == 6:
							port = "other"
						case len(ways) > 0:
							port = "w:" + ways[[]int{0, 1, 0, 3, 0, 2, 0, 1}[h%8]%len(ways)].ID
						}
					}
					if len(log) > 0 {
						switch last := log[len(log)-1]; {
						case port == "ok" && last["type"] == "book":
							vars["meeting.id"] = "0"
						case port == "ok" && last["type"] == "make_order":
							vars["order.id"] = "0"
						}
						log[len(log)-1]["o"] = port
					}
					i := slices.IndexFunc(g.Edges, func(e autoEdge) bool { return e.From == box && first(e.Port, "ok") == port })
					if i < 0 {
						break
					}
					box, at = g.Edges[i].To, at.Add(time.Duration(4+n%9)*time.Minute)
				}
				b, _ := json.Marshal(log)
				if _, err := tx.Exec(ctx, `INSERT INTO automation_runs(company_id,automation_id,event,contact_id,title,vars,given,steps,pc,log,status,started_at,ended_at,touched_at,version) VALUES($1,$2,$3,$4,$5,$6,$6,$7,$8,$9,'done',$10,$11,$11,1)`,
					co, id, w.Event, p.ID, p.Name, mustJSON(vars), prog, len(g.Nodes), b, time.Now().Add(-time.Duration(5+n*17)*time.Hour), at); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
