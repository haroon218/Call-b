package api

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// organization shows a company that contacts work for: its people, its business and what happened.
func (s *Server) organization(r *http.Request, id *Ident) (any, error) {
	if !id.moduleOn("crm") {
		return nil, forbidden()
	}
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	out, deals, tickets := M{}, id.Can("deals.view"), id.Can("tickets.view")
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		if out["company"], err = db.One(ctx, tx, resources["organizations"].selectSQL()+" WHERE t.id=$1", n); err != nil {
			return
		}
		if out["people"], err = db.List(ctx, tx, "SELECT k.id,k.name,k.job_title,k.phone,k.email,k.status,(SELECT max(started_at) FROM calls c WHERE c.contact_id=k.id) AS last_call_at FROM contacts k WHERE k.org_id=$1 ORDER BY k.name LIMIT 300", n); err != nil {
			return
		}
		if deals {
			if out["deals"], err = db.List(ctx, tx, resources["deals"].selectSQL()+" WHERE t.org_id=$1 ORDER BY t.closed_at NULLS FIRST,t.id DESC LIMIT 200", n); err != nil {
				return
			}
			if out["totals"], err = db.One(ctx, tx, "SELECT coalesce(sum("+atHome("d")+") FILTER (WHERE g.kind='open'),0) AS open,count(*) FILTER (WHERE g.kind='open') AS open_n,coalesce(sum("+atHome("d")+") FILTER (WHERE g.kind='won'),0) AS won,count(*) FILTER (WHERE g.kind='won') AS won_n,count(*) FILTER (WHERE g.kind='lost') AS lost_n FROM deals d JOIN stages g ON g.id=d.stage_id WHERE d.org_id=$1", n); err != nil {
				return
			}
		}
		out["items"], err = db.List(ctx, tx, `SELECT * FROM (
			SELECT 'call' AS type,c.id,c.started_at AS at,c.direction AS a,c.result AS b,coalesce(nullif(c.notes,''),(SELECT t.summary FROM call_texts t WHERE t.call_id=c.id),'') AS text,(SELECT name FROM users u WHERE u.id=c.agent_id) AS by,c.talk_seconds AS n,k.id AS contact_id,k.name AS contact FROM calls c JOIN contacts k ON k.id=c.contact_id WHERE k.org_id=$1
			UNION ALL SELECT 'note',t.id,t.created_at,'','',t.body,(SELECT name FROM users u WHERE u.id=t.user_id),0,k.id,k.name FROM notes t JOIN contacts k ON k.id=t.contact_id WHERE k.org_id=$1
			UNION ALL SELECT 'ticket',t.id,t.created_at,t.status,t.priority,`+ticketRef+`||' '||t.subject,(SELECT name FROM users u WHERE u.id=t.assignee_id),0,k.id,k.name FROM tickets t JOIN contacts k ON k.id=t.contact_id WHERE t.merged_into IS NULL AND k.org_id=$1 AND $2::boolean
			UNION ALL SELECT 'task',t.id,coalesce(t.done_at,t.due_at,t.created_at),t.kind,CASE WHEN t.done_at IS NULL THEN 'open' ELSE 'done' END,t.title,(SELECT name FROM users u WHERE u.id=t.assignee_id),0,k.id,k.name FROM tasks t JOIN contacts k ON k.id=t.contact_id WHERE k.org_id=$1
		) x ORDER BY at DESC LIMIT 150`, n, tickets)
		return
	})
	return out, err
}

// stuckDeals tells once when a deal stays too long in its stage.
func (s *Server) stuckDeals(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `UPDATE deals t SET stuck_told_at=now() FROM stages g WHERE t.id IN (SELECT t.id FROM deals t WHERE t.stuck_told_at IS NULL AND (`+dealStuck+`) LIMIT 500) AND g.id=t.stage_id
		RETURNING t.company_id,t.id,t.title,t.amount::float8,g.name,extract(day FROM now()-t.stage_since)::int,t.owner_id,t.contact_id`)
	if err != nil {
		slog.Error("stuck deals", "err", err)
		return
	}
	type stuck struct {
		Company, ID    int64
		Title          string
		Amount         float64
		Stage          string
		Days           int
		Owner, Contact *int64
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[stuck])
	if err != nil {
		slog.Error("stuck deals", "err", err)
		return
	}
	for _, d := range list {
		s.Emit(d.Company, "deal.stuck", M{"id": d.ID, "title": d.Title, "amount": d.Amount, "stage": d.Stage, "days": d.Days, "owner_id": d.Owner, "contact_id": d.Contact})
	}
}

// dealMoves is the way of a deal through the stages.
func (s *Server) dealMoves(r *http.Request, id *Ident) (out any, err error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out, err = db.List(r.Context(), tx, "SELECT m.at,m.seconds,coalesce(a.name,'') AS was,coalesce(b.name,'') AS now,b.kind,b.color,coalesce(u.name,'') AS by FROM deal_moves m LEFT JOIN stages a ON a.id=m.from_stage LEFT JOIN stages b ON b.id=m.to_stage LEFT JOIN users u ON u.id=m.user_id WHERE m.deal_id=$1 ORDER BY m.id DESC LIMIT 100", n)
		return
	})
	return
}
