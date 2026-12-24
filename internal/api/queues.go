package api

import (
	"net/http"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/jackc/pgx/v5"
)

// queueCall changes the place of a waiting caller.
func (s *Server) queueCall(r *http.Request, id *Ident) (any, error) {
	call, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Op       string `json:"op"`
		Priority int    `json:"priority"`
		User     int64  `json:"user_id"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if err = s.PBX.QueueCall(id.Company, call, id.User, in.Op, in.Priority, in.User); err != nil {
		return nil, s.pbxErr(err)
	}
	s.audit(r, id, "queue_"+in.Op, "calls", call, M{"priority": in.Priority, "user_id": in.User})
	return nil, nil
}

// roomAct lets a supervisor run a conference.
func (s *Server) roomAct(r *http.Request, id *Ident) (any, error) {
	room, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Op   string   `json:"op"`
		Call int64    `json:"call_id"`
		Dest pbx.Dest `json:"dest"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if in.Dest.Type == "number" {
		in.Dest.Number = cleanNumber(in.Dest.Number)
	}
	if err = s.PBX.RoomAct(id.Company, room, id.User, in.Op, in.Call, in.Dest); err != nil {
		return nil, s.pbxErr(err)
	}
	s.audit(r, id, "room_"+in.Op, "conference_rooms", room, M{"call_id": in.Call, "number": in.Dest.Number})
	return nil, nil
}

// queueToday lists the last calls of a queue.
func (s *Server) queueToday(r *http.Request, id *Ident) (any, error) {
	q, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	out := M{}
	return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		if out["calls"], err = db.List(ctx, tx, `SELECT c.id,c.direction,CASE WHEN c.direction='outbound' THEN c.to_number ELSE c.from_number END AS phone,k.name,c.contact_id,c.result,c.queued_at,c.wait_seconds,c.talk_seconds,u.name AS agent
			FROM calls c LEFT JOIN contacts k ON k.id=c.contact_id LEFT JOIN users u ON u.id=c.agent_id WHERE c.queue_id=$1 AND c.queued_at IS NOT NULL AND c.ended_at IS NOT NULL ORDER BY c.queued_at DESC LIMIT 25`, q); err != nil {
			return
		}
		return
	})
}

// queueAgents is the grid of people and queues.
func (s *Server) queueAgents(r *http.Request, id *Ident) (any, error) {
	out := M{"can_assign": id.Can("queues.edit"), "can_sign": id.Can("floor.control") || id.Can("queues.edit")}
	return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		if out["queues"], err = db.List(ctx, tx, "SELECT id,name,number,strategy,required_skill,enabled,open_join FROM queues ORDER BY name"); err != nil {
			return
		}
		if out["people"], err = db.List(ctx, tx, `SELECT u.id,u.name,ro.name AS role,x.number AS extension,u.skills,'agent.use'=ANY(ro.permissions) AS can_call FROM users u LEFT JOIN roles ro ON ro.id=u.role_id LEFT JOIN extensions x ON x.user_id=u.id AND x.enabled
			WHERE u.status='active' AND u.client_id IS NULL AND ('agent.use'=ANY(ro.permissions) OR EXISTS (SELECT 1 FROM queue_members m WHERE m.user_id=u.id)) ORDER BY u.name`); err != nil {
			return
		}
		out["members"], err = db.List(ctx, tx, "SELECT queue_id,user_id,level,signed_in,changed_at FROM queue_members")
		return
	})
}

// queueAgentSet applies cells of the grid. Level 0 takes the person out of the queue.
func (s *Server) queueAgentSet(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Set []struct {
			Queue int64 `json:"queue_id"`
			User  int64 `json:"user_id"`
			Level *int  `json:"level"`
			In    *bool `json:"signed_in"`
		} `json:"set"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if len(in.Set) == 0 || len(in.Set) > 2000 {
		return nil, badField("set", "Nothing to change.")
	}
	edit := id.Can("queues.edit")
	if !edit && !id.Can("floor.control") {
		return nil, forbidden()
	}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		for _, x := range in.Set {
			var ok bool
			if tx.QueryRow(ctx, "SELECT true FROM users u,queues q WHERE u.id=$1 AND q.id=$2 AND u.client_id IS NULL", x.User, x.Queue).Scan(&ok); !ok {
				return notFound()
			}
			if x.Level != nil {
				if !edit {
					return forbidden()
				}
				var err error
				switch l := *x.Level; {
				case l == 0:
					_, err = tx.Exec(ctx, "DELETE FROM queue_members WHERE queue_id=$1 AND user_id=$2", x.Queue, x.User)
				case l < 0 || l > 10:
					return badField("level", "Use a level from 1 to 10.")
				default:
					_, err = tx.Exec(ctx, "INSERT INTO queue_members(company_id,queue_id,user_id,level) VALUES($1,$2,$3,$4) ON CONFLICT (queue_id,user_id) DO UPDATE SET level=excluded.level", id.Company, x.Queue, x.User, l)
				}
				if err != nil {
					return err
				}
			}
			if x.In != nil {
				if _, err := tx.Exec(ctx, "UPDATE queue_members SET signed_in=$3,changed_at=now() WHERE queue_id=$1 AND user_id=$2 AND signed_in<>$3", x.Queue, x.User, *x.In); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "assigned", "queues", nil, M{"set": in.Set})
	s.changed("queue_members", id.Company)
	return nil, nil
}

// deskQueue lets an agent sign in to and out of their own queues.
func (s *Server) deskQueue(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Queue int64 `json:"queue_id"`
		In    bool  `json:"signed_in"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	return nil, s.pbxErr(s.PBX.SignQueue(id.Company, id.User, in.Queue, in.In))
}
