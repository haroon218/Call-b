package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// Colleagues write to each other. What two people or a group write is read by nobody else, not by an administrator and not by the platform:
// companies have no right on these tables, and every way in here asks for the membership first.

const talkMost = 25 << 20

// talkLinks are the records that a message can point to: the words for it, and who may point to it.
var talkLinks = map[string]struct{ Table, Title, Perm, Mod, Name string }{
	"contacts":      {"contacts", "coalesce(nullif(t.name,''),nullif(t.phone,''),t.email)", "contacts.view", "", "Contact"},
	"organizations": {"organizations", "t.name", "contacts.view", "crm", "Company"},
	"deals":         {"deals", "t.title", "deals.view", "crm", "Deal"},
	"quotes":        {"quotes", "concat_ws(' ',nullif(t.number::text,''),t.title)", "deals.view", "crm", "Quote"},
	"papers":        {"papers", "t.title", "papers.view", "crm", "Document"},
	"bills":         {"bills", "coalesce(nullif(t.label,''),nullif(t.title,''),'Draft')", "bills.view", "crm", "Invoice"},
	"tickets":       {"tickets", "'#'||t.number||' '||t.subject", "tickets.view", "crm", "Ticket"},
	"calls":         {"calls", "coalesce((SELECT nullif(k.name,'') FROM contacts k WHERE k.id=t.contact_id),nullif(CASE t.direction WHEN 'inbound' THEN t.from_number ELSE t.to_number END,''),'Call')||', '||to_char(t.started_at,'DD Mon')", "calls.view|agent.use|floor.view", "", "Call"},
	"conversations": {"conversations", "coalesce(nullif(t.peer_name,''),(SELECT nullif(k.name,'') FROM contacts k WHERE k.id=t.contact_id),t.peer_id)", "inbox.view", "", "Chat"},
	"orders":        {"orders", "coalesce(nullif(t.number,''),t.id::text)||' '||t.customer_name", "orders.view", "robocall", "Order"},
	"chat_orders":   {"chat_orders", "'#'||t.id||' '||t.name", "inbox.view", "", "Order"},
}

type talkRoom struct {
	ID       int64
	Kind     string
	Name     string
	About    string
	By       *int64
	Closed   *time.Time
	Member   bool
	Since    int64
	ReadTo   int64
	Muted    bool
	Everyone int
}

// talker checks that this person may use the chat at all.
func (s *Server) talker(ctx context.Context, id *Ident) error {
	if id.outside() || id.Client != 0 || id.key || id.Company == 0 {
		return &Err{403, "private", "This chat belongs to the people of the company alone.", ""}
	}
	var on bool
	if err := s.DB.Sys.QueryRow(ctx, "SELECT talk_on FROM companies WHERE id=$1", id.Company).Scan(&on); err != nil {
		return err
	}
	if !on {
		return &Err{403, "off", "Your company has turned this chat off.", ""}
	}
	return nil
}

// room reads a room for one person. An open room can be looked at by everybody, everything else only by its members.
func (s *Server) talkRoom(ctx context.Context, id *Ident, n int64) (*talkRoom, error) {
	if err := s.talker(ctx, id); err != nil {
		return nil, err
	}
	var r talkRoom
	err := s.DB.Sys.QueryRow(ctx, `SELECT r.id,r.kind,r.name,r.about,r.created_by,r.closed_at,m.user_id IS NOT NULL,coalesce(m.since,0),coalesce(m.read_to,0),coalesce(m.muted,false),(SELECT count(*) FROM talk_members x WHERE x.room_id=r.id)
		FROM talk_rooms r LEFT JOIN talk_members m ON m.room_id=r.id AND m.user_id=$3 WHERE r.id=$1 AND r.company_id=$2 AND (m.user_id IS NOT NULL OR r.kind='open')`, n, id.Company, id.User).
		Scan(&r.ID, &r.Kind, &r.Name, &r.About, &r.By, &r.Closed, &r.Member, &r.Since, &r.ReadTo, &r.Muted, &r.Everyone)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound()
	}
	return &r, err
}

// keeper may change a room: who made it, or who looks after the rooms of the company.
func (r *talkRoom) keeper(id *Ident) bool {
	return r.Kind != "direct" && (r.By != nil && *r.By == id.User || r.Kind == "open" && id.Can("talk.manage") || r.By == nil && r.Member)
}

func (s *Server) talkMembers(ctx context.Context, room int64) (l []int64) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT user_id FROM talk_members WHERE room_id=$1", room)
	if err == nil {
		l, _ = pgx.CollectRows(rows, pgx.RowTo[int64])
	}
	return
}

// talkTell lets the screens of a room know that something changed.
func (s *Server) talkTell(ctx context.Context, room int64, v M) {
	v["room"] = room
	for _, u := range s.talkMembers(ctx, room) {
		s.Hub.ToUser(u, "talk", v)
	}
}

const talkCols = `m.id,m.user_id,coalesce(u.name,m.who) AS who,m.kind,CASE WHEN m.deleted_at IS NULL THEN m.body ELSE '' END AS body,m.at,m.edited_at,m.deleted_at IS NOT NULL AS gone,m.tells,
	CASE WHEN m.deleted_at IS NULL AND m.link_id IS NOT NULL THEN json_build_object('res',m.link_res,'id',m.link_id,'title',m.link_title) END AS link,
	CASE WHEN m.deleted_at IS NULL AND m.file_name<>'' THEN json_build_object('name',m.file_name,'mime',m.file_mime,'size',m.file_size) END AS file,
	(SELECT json_build_object('id',q.id,'who',coalesce(qu.name,q.who),'body',CASE WHEN q.deleted_at IS NULL THEN left(coalesce(nullif(q.body,''),q.file_name),160) ELSE '' END) FROM talk_messages q LEFT JOIN users qu ON qu.id=q.user_id WHERE q.id=m.reply_to) AS reply`

// talkUnread counts what is new for a person: all of it, and what speaks to them.
func (s *Server) talkUnread(ctx context.Context, id *Ident) (n int) {
	s.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM talk_members b JOIN talk_rooms r ON r.id=b.room_id JOIN talk_messages m ON m.room_id=b.room_id AND m.id>b.read_to AND m.id>b.since WHERE b.user_id=$1 AND b.company_id=$2 AND r.closed_at IS NULL AND m.kind='text' AND m.deleted_at IS NULL AND m.user_id IS DISTINCT FROM $1 AND (NOT b.muted OR $1=ANY(m.tells) OR 0=ANY(m.tells))", id.User, id.Company).Scan(&n)
	return
}

func (s *Server) talkRoutes() {
	h := s.handle
	const use = "talk.use"
	h("GET /api/talk", use, s.talkHome)
	h("GET /api/talk/people", use, func(r *http.Request, id *Ident) (any, error) {
		if err := s.talker(r.Context(), id); err != nil {
			return nil, err
		}
		l, err := s.talkPeople(r.Context(), id)
		return M{"people": l}, err
	})
	h("POST /api/talk/rooms", use, s.talkNew)
	h("GET /api/talk/rooms/{id}", use, s.talkRead)
	h("PATCH /api/talk/rooms/{id}", use, s.talkChange)
	h("POST /api/talk/rooms/{id}/people", use, s.talkAdd)
	h("DELETE /api/talk/rooms/{id}/people/{user}", use, s.talkDrop)
	h("POST /api/talk/rooms/{id}/join", use, func(r *http.Request, id *Ident) (any, error) {
		ctx := r.Context()
		room, err := s.roomOf(r, id)
		if err != nil {
			return nil, err
		}
		if room.Closed != nil {
			return nil, conflict("This room is closed.")
		}
		if room.Member {
			return M{"ok": true}, nil
		}
		if _, err = s.DB.Sys.Exec(ctx, "INSERT INTO talk_members(room_id,user_id,company_id,read_to) SELECT $1,$2,$3,coalesce(max(id),0) FROM talk_messages WHERE room_id=$1 ON CONFLICT DO NOTHING", room.ID, id.User, id.Company); err != nil {
			return nil, err
		}
		return M{"ok": true}, s.talkInfo(ctx, id, room.ID, id.Name+" joined.")
	})
	h("POST /api/talk/rooms/{id}/mute", use, func(r *http.Request, id *Ident) (any, error) {
		var in struct{ On bool }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		room, err := s.roomOf(r, id)
		if err != nil {
			return nil, err
		}
		_, err = s.DB.Sys.Exec(r.Context(), "UPDATE talk_members SET muted=$3 WHERE room_id=$1 AND user_id=$2", room.ID, id.User, in.On)
		s.Hub.ToUser(id.User, "talk", M{"room": room.ID, "read": true})
		return M{"on": in.On}, err
	})
	h("POST /api/talk/rooms/{id}/read", use, func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			To   int64
			From int64 // not read any more from this message on
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		room, err := s.roomOf(r, id)
		if err != nil {
			return nil, err
		}
		if in.From > 0 {
			_, err = s.DB.Sys.Exec(r.Context(), "UPDATE talk_members SET read_to=$3-1,mailed_to=greatest(mailed_to,(SELECT coalesce(max(id),0) FROM talk_messages WHERE room_id=$1)) WHERE room_id=$1 AND user_id=$2", room.ID, id.User, in.From)
		} else {
			_, err = s.DB.Sys.Exec(r.Context(), "UPDATE talk_members SET read_to=greatest(read_to,least($3::bigint,(SELECT coalesce(max(id),0) FROM talk_messages WHERE room_id=$1))) WHERE room_id=$1 AND user_id=$2", room.ID, id.User, in.To)
		}
		s.Hub.ToUser(id.User, "talk", M{"room": room.ID, "read": true})
		if room.Kind == "direct" {
			for _, u := range s.talkMembers(r.Context(), room.ID) {
				if u != id.User {
					s.Hub.ToUser(u, "talk", M{"room": room.ID, "seen": true})
				}
			}
		}
		return M{"ok": true}, err
	})
	h("POST /api/talk/rooms/{id}/typing", use, func(r *http.Request, id *Ident) (any, error) {
		room, err := s.roomOf(r, id)
		if err != nil || !room.Member {
			return nil, err
		}
		for _, u := range s.talkMembers(r.Context(), room.ID) {
			if u != id.User {
				s.Hub.ToUser(u, "talk_typing", M{"room": room.ID, "user": id.User, "name": id.Name})
			}
		}
		return nil, nil
	})
	h("POST /api/talk/rooms/{id}/messages", use, s.talkSend)
	h("PATCH /api/talk/messages/{id}", use, func(r *http.Request, id *Ident) (any, error) {
		var in struct{ Body string }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Body = strings.TrimSpace(in.Body); in.Body == "" || len([]rune(in.Body)) > 8000 {
			return nil, badField("body", "Write between 1 and 8,000 characters.")
		}
		return s.talkMine(r, id, "UPDATE talk_messages SET body=$3,edited_at=now() WHERE id=$1 AND user_id=$2 AND deleted_at IS NULL AND kind='text' RETURNING room_id,''", in.Body)
	})
	h("DELETE /api/talk/messages/{id}", use, func(r *http.Request, id *Ident) (any, error) {
		return s.talkMine(r, id, "WITH o AS (SELECT id,token FROM talk_messages WHERE id=$1) UPDATE talk_messages m SET deleted_at=now(),body='',link_res='',link_id=NULL,link_title='',file_name='',token=NULL FROM o WHERE m.id=o.id AND m.user_id=$2 AND m.deleted_at IS NULL AND m.kind='text' RETURNING m.room_id,coalesce(o.token,'')")
	})
	h("GET /api/talk/messages/{id}/file", use, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		f, room := recordFile{ID: n}, int64(0)
		if err = s.DB.Sys.QueryRow(r.Context(), "SELECT room_id,file_name,file_mime,token FROM talk_messages WHERE id=$1 AND company_id=$2 AND token IS NOT NULL AND deleted_at IS NULL", n, id.Company).Scan(&room, &f.Name, &f.Mime, &f.Token); err != nil {
			return nil, notFound()
		}
		if x, err := s.talkRoom(r.Context(), id, room); err != nil {
			return nil, err
		} else if x.Since >= n {
			return nil, notFound()
		}
		return s.sendFile(&f)
	})
	h("GET /api/talk/search", use, func(r *http.Request, id *Ident) (any, error) {
		if err := s.talker(r.Context(), id); err != nil {
			return nil, err
		}
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		if len([]rune(q)) < 2 {
			return M{"rows": []any{}}, nil
		}
		l, err := db.List(r.Context(), s.DB.Sys, `SELECT m.id,m.room_id,m.at,coalesce(u.name,m.who) AS who,left(coalesce(nullif(m.body,''),nullif(m.file_name,''),m.link_title),300) AS body,r.kind,CASE r.kind WHEN 'direct' THEN coalesce((SELECT x.name FROM talk_members o JOIN users x ON x.id=o.user_id WHERE o.room_id=r.id AND o.user_id<>$1 LIMIT 1),'') ELSE r.name END AS room
			FROM talk_messages m JOIN talk_rooms r ON r.id=m.room_id LEFT JOIN talk_members b ON b.room_id=r.id AND b.user_id=$1 LEFT JOIN users u ON u.id=m.user_id
			WHERE m.company_id=$2 AND (b.user_id IS NOT NULL OR r.kind='open') AND m.id>coalesce(b.since,0) AND m.deleted_at IS NULL AND m.kind='text' AND (m.body ILIKE $3 OR m.file_name ILIKE $3 OR m.link_title ILIKE $3) ORDER BY m.id DESC LIMIT 60`,
			id.User, id.Company, "%"+strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q)+"%")
		return M{"rows": l}, err
	})
	// What colleagues wrote about one record, only from rooms that this person can read.
	h("GET /api/talk/about/{res}/{row}", use, func(r *http.Request, id *Ident) (any, error) {
		if err := s.talker(r.Context(), id); err != nil {
			return M{"rows": []any{}}, nil // no chat, no box
		}
		l, err := db.List(r.Context(), s.DB.Sys, `SELECT m.id,m.room_id,m.at,coalesce(u.name,m.who) AS who,left(m.body,300) AS body,r.kind,r.name AS room,(SELECT count(*) FROM talk_messages a WHERE a.reply_to=m.id AND a.deleted_at IS NULL) AS answers
			FROM talk_messages m JOIN talk_rooms r ON r.id=m.room_id LEFT JOIN talk_members b ON b.room_id=r.id AND b.user_id=$1 LEFT JOIN users u ON u.id=m.user_id
			WHERE m.company_id=$2 AND m.link_res=$3 AND m.link_id=$4 AND (b.user_id IS NOT NULL OR r.kind='open') AND m.id>coalesce(b.since,0) AND m.deleted_at IS NULL ORDER BY m.id DESC LIMIT 20`, id.User, id.Company, r.PathValue("res"), atoi(r.PathValue("row")))
		return M{"rows": l, "on": true}, err
	})
	// The rooms that automations can write to.
	h("GET /api/talk-rooms", "api.edit|outreach.edit|flows.edit", func(r *http.Request, id *Ident) (any, error) {
		l, err := db.List(r.Context(), s.DB.Sys, "SELECT id,name FROM talk_rooms WHERE company_id=$1 AND kind='open' AND closed_at IS NULL ORDER BY name", id.Company)
		return M{"rows": l}, err
	})
	h("GET /api/talk-setup", "settings.edit", func(r *http.Request, id *Ident) (any, error) {
		return db1(r.Context(), s, `SELECT talk_on AS "on",talk_groups AS groups,talk_files AS files,(SELECT count(*) FROM talk_messages m WHERE m.company_id=c.id AND m.at>now()-interval '30 days' AND m.kind='text') AS month,(SELECT count(DISTINCT user_id) FROM talk_messages m WHERE m.company_id=c.id AND m.at>now()-interval '30 days' AND m.kind='text') AS writers,(SELECT coalesce(sum(file_size),0) FROM talk_messages m WHERE m.company_id=c.id AND m.token IS NOT NULL)::bigint AS used,coalesce((SELECT days FROM data_keep k WHERE k.company_id=c.id AND k.kind='talk'),0) AS days FROM companies c WHERE c.id=$1`, id.Company)
	})
	h("PUT /api/talk-setup", "settings.edit", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			On, Files bool
			Groups    string
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Groups != "all" && in.Groups != "managers" {
			return nil, badField("groups", "Choose who may make groups.")
		}
		_, err := s.DB.Sys.Exec(r.Context(), "UPDATE companies SET talk_on=$2,talk_groups=$3,talk_files=$4 WHERE id=$1", id.Company, in.On, in.Groups, in.Files)
		s.audit(r, id, "changed", "talk_setup", id.Company, M{"on": in.On, "groups": in.Groups, "files": in.Files})
		s.Hub.ToPerm(id.Company, "", "account", M{}) // the page comes or goes for everybody at once
		return in, err
	})
}

func (s *Server) roomOf(r *http.Request, id *Ident) (*talkRoom, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return s.talkRoom(r.Context(), id, n)
}

// talkMine changes one message of the person who asks.
func (s *Server) talkMine(r *http.Request, id *Ident, sql string, more ...any) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	if err = s.talker(r.Context(), id); err != nil {
		return nil, err
	}
	var room int64
	var token string
	if err = s.DB.Sys.QueryRow(r.Context(), sql, append([]any{n, id.User}, more...)...).Scan(&room, &token); errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound()
	} else if err != nil {
		return nil, err
	}
	if token != "" {
		os.Remove(s.mediaPath(token))
	}
	s.talkTell(r.Context(), room, M{"id": n, "changed": true})
	return M{"ok": true}, nil
}

// talkPeople are the colleagues, with who is there and what they do right now.
func (s *Server) talkPeople(ctx context.Context, id *Ident) ([]M, error) {
	rows, err := s.DB.Sys.Query(ctx, `SELECT u.id,u.name,coalesce(o.name,''),coalesce((SELECT e.number FROM extensions e WHERE e.user_id=u.id ORDER BY e.id LIMIT 1),''),coalesce((SELECT g.state FROM agent_state_log g WHERE g.user_id=u.id AND g.ended_at IS NULL ORDER BY g.id DESC LIMIT 1),''),
		EXISTS (SELECT 1 FROM leaves l WHERE l.user_id=u.id AND l.state='approved' AND now()>=l.starts_at AND now()<l.ends_at)
		FROM users u LEFT JOIN roles o ON o.id=u.role_id WHERE u.company_id=$1 AND u.id<>$2 AND u.status='active' AND NOT u.is_super AND 'talk.use'=ANY(o.permissions) ORDER BY u.name`, id.Company, id.User)
	if err != nil {
		return nil, err
	}
	out := []M{}
	_, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (x int, err error) {
		var n int64
		var name, role, ext, state string
		var away bool
		if err = r.Scan(&n, &name, &role, &ext, &state, &away); err != nil {
			return
		}
		on := s.Hub.Online(n)
		if !on {
			state = ""
		}
		out = append(out, M{"id": n, "name": name, "role": role, "ext": ext, "online": on, "state": state, "away": away})
		return
	})
	return out, err
}

func (s *Server) talkHome(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	if err := s.talker(ctx, id); err != nil {
		return nil, err
	}
	rooms, err := db.List(ctx, s.DB.Sys, `SELECT r.id,r.kind,r.about,r.last_at,b.muted,
		CASE r.kind WHEN 'direct' THEN coalesce(o.name,'Former colleague') ELSE r.name END AS name,o.id AS user_id,(SELECT count(*) FROM talk_members x WHERE x.room_id=r.id) AS people,
		(SELECT json_build_object('who',CASE WHEN l.user_id=$1 THEN 'You' ELSE split_part(coalesce(u.name,l.who),' ',1) END,'body',CASE WHEN l.deleted_at IS NOT NULL THEN 'Message deleted' ELSE left(coalesce(nullif(l.body,''),nullif(l.file_name,''),l.link_title),140) END,'info',l.kind='info','at',l.at) FROM talk_messages l LEFT JOIN users u ON u.id=l.user_id WHERE l.room_id=r.id AND l.id>b.since ORDER BY l.id DESC LIMIT 1) AS last,
		n.n AS unread,n.me AS named
		FROM talk_members b JOIN talk_rooms r ON r.id=b.room_id LEFT JOIN LATERAL (SELECT u.id,u.name FROM talk_members x JOIN users u ON u.id=x.user_id WHERE r.kind='direct' AND x.room_id=r.id AND x.user_id<>$1 LIMIT 1) o ON true
		CROSS JOIN LATERAL (SELECT count(*) AS n,count(*) FILTER (WHERE $1=ANY(m.tells) OR 0=ANY(m.tells)) AS me FROM talk_messages m WHERE m.room_id=r.id AND m.id>b.read_to AND m.id>b.since AND m.kind='text' AND m.deleted_at IS NULL AND m.user_id IS DISTINCT FROM $1) n
		WHERE b.user_id=$1 AND r.company_id=$2 AND r.closed_at IS NULL ORDER BY r.last_at DESC LIMIT 300`, id.User, id.Company)
	if err != nil {
		return nil, err
	}
	open, err := db.List(ctx, s.DB.Sys, "SELECT r.id,r.name,r.about,r.closed_at IS NOT NULL AS closed,(SELECT count(*) FROM talk_members x WHERE x.room_id=r.id) AS people FROM talk_rooms r WHERE r.company_id=$2 AND r.kind='open' AND (r.closed_at IS NULL OR $3) AND NOT EXISTS (SELECT 1 FROM talk_members x WHERE x.room_id=r.id AND x.user_id=$1 AND r.closed_at IS NULL) ORDER BY r.closed_at IS NOT NULL,r.name", id.User, id.Company, id.Can("talk.manage"))
	if err != nil {
		return nil, err
	}
	people, err := s.talkPeople(ctx, id)
	if err != nil {
		return nil, err
	}
	groups, files, err := s.talkRules(ctx, id)
	return M{"rooms": rooms, "open": open, "people": people, "groups": groups, "manage": id.Can("talk.manage"), "files": files}, err
}

// talkRules says whether this person may make groups, and send files.
func (s *Server) talkRules(ctx context.Context, id *Ident) (groups, files bool, err error) {
	var who string
	err = s.DB.Sys.QueryRow(ctx, "SELECT talk_groups,talk_files FROM companies WHERE id=$1", id.Company).Scan(&who, &files)
	return who == "all" || id.Can("talk.manage"), files, err
}

// colleagues keeps the people of a list who work here and may use the chat.
func (s *Server) colleagues(ctx context.Context, company int64, l []int64) (out []int64, names []string, err error) {
	if len(l) == 0 {
		return
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT u.id,u.name FROM users u JOIN roles o ON o.id=u.role_id WHERE u.company_id=$1 AND u.id=ANY($2) AND u.status='active' AND NOT u.is_super AND 'talk.use'=ANY(o.permissions) ORDER BY u.name", company, l)
	if err != nil {
		return
	}
	var n int64
	var name string
	_, err = pgx.ForEachRow(rows, []any{&n, &name}, func() error { out, names = append(out, n), append(names, name); return nil })
	return
}

// direct finds the chat between two people, or begins it.
func (s *Server) talkDirect(ctx context.Context, company, a, b int64) (n int64, err error) {
	pair := fmt.Sprintf("%d:%d", min(a, b), max(a, b))
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "INSERT INTO talk_rooms(company_id,kind,pair,created_by) VALUES($1,'direct',$2,$3) ON CONFLICT(company_id,pair) DO UPDATE SET closed_at=NULL RETURNING id", company, pair, a).Scan(&n); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO talk_members(room_id,user_id,company_id) SELECT $1,u,$2 FROM unnest(ARRAY[$3::bigint,$4::bigint]) u ON CONFLICT DO NOTHING", n, company, a, b)
		return err
	})
	return
}

func (s *Server) talkNew(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	if err := s.talker(ctx, id); err != nil {
		return nil, err
	}
	var in struct {
		User        int64
		Users       []int64
		Open        bool
		Name, About string
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if in.User != 0 {
		l, _, err := s.colleagues(ctx, id.Company, []int64{in.User})
		if err != nil {
			return nil, err
		}
		if len(l) == 0 || in.User == id.User {
			return nil, badField("user", "Choose a colleague who uses the chat.")
		}
		n, err := s.talkDirect(ctx, id.Company, id.User, in.User)
		return M{"id": n}, err
	}
	groups, _, err := s.talkRules(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.Open && !id.Can("talk.manage") {
		return nil, &Err{403, "forbidden", "Only people who look after the rooms can make an open room.", "open"}
	} else if !groups {
		return nil, &Err{403, "forbidden", "In your company only some people can make groups. You can write to every colleague directly.", ""}
	}
	if in.Name = strings.TrimSpace(in.Name); in.Name == "" || len([]rune(in.Name)) > 80 || len([]rune(in.About)) > 300 {
		return nil, badField("name", "Write a name with at most 80 characters.")
	}
	l, names, err := s.colleagues(ctx, id.Company, in.Users)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 && !in.Open {
		return nil, badField("users", "Choose at least one colleague.")
	}
	if !slices.Contains(l, id.User) {
		l = append(l, id.User)
	}
	var n int64
	if err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "INSERT INTO talk_rooms(company_id,kind,name,about,created_by) VALUES($1,$2,$3,$4,$5) RETURNING id", id.Company, map[bool]string{true: "open", false: "group"}[in.Open], in.Name, strings.TrimSpace(in.About), id.User).Scan(&n); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO talk_members(room_id,user_id,company_id) SELECT $1,u,$2 FROM unnest($3::bigint[]) u", n, id.Company, l)
		return err
	}); err != nil {
		return nil, err
	}
	names = slices.DeleteFunc(names, func(x string) bool { return x == id.Name })
	text := id.Name + " made this " + map[bool]string{true: "room", false: "group"}[in.Open]
	if len(names) > 0 {
		text += " with " + nameList(names)
	}
	return M{"id": n}, s.talkInfo(ctx, id, n, text+".")
}

func nameList(l []string) string {
	if len(l) > 6 {
		l = append(slices.Clone(l[:5]), fmt.Sprintf("%d more", len(l)-5))
	}
	if len(l) < 2 {
		return strings.Join(l, "")
	}
	return strings.Join(l[:len(l)-1], ", ") + " and " + l[len(l)-1]
}

// talkInfo writes a line about the room itself.
func (s *Server) talkInfo(ctx context.Context, id *Ident, room int64, text string) error {
	var n int64
	err := s.DB.Sys.QueryRow(ctx, "WITH r AS (UPDATE talk_rooms SET last_at=now() WHERE id=$2) INSERT INTO talk_messages(company_id,room_id,user_id,who,kind,body) VALUES($1,$2,$3,$4,'info',$5) RETURNING id", id.Company, room, null(id.User), id.Name, text).Scan(&n)
	s.talkTell(ctx, room, M{"id": n, "info": true})
	return err
}

func (s *Server) talkRead(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	room, err := s.roomOf(r, id)
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	where, order, args := "m.room_id=$1 AND m.id>$2", "DESC", []any{room.ID, room.Since}
	switch {
	case q.Get("before") != "":
		where += " AND m.id<$3"
		args = append(args, atoi(q.Get("before")))
	case q.Get("after") != "": // also what was changed or deleted since the page asked
		where += " AND m.id>$3"
		order = "ASC"
		args = append(args, atoi(q.Get("after")))
	case q.Get("around") != "":
		where += " AND m.id>=(SELECT coalesce(min(id),0) FROM (SELECT id FROM talk_messages WHERE room_id=$1 AND id<=$3 ORDER BY id DESC LIMIT 20) x)"
		order = "ASC"
		args = append(args, atoi(q.Get("around")))
	case q.Get("only") != "":
		where += " AND m.id=$3"
		args = append(args, atoi(q.Get("only")))
	}
	l, err := db.List(ctx, s.DB.Sys, "SELECT * FROM (SELECT "+talkCols+" FROM talk_messages m LEFT JOIN users u ON u.id=m.user_id WHERE "+where+" ORDER BY m.id "+order+" LIMIT 60) x ORDER BY id", args...)
	if err != nil {
		return nil, err
	}
	out := M{"messages": l}
	if q.Get("before")+q.Get("after")+q.Get("only") != "" {
		return out, nil
	}
	info, err := db.One(ctx, s.DB.Sys, "SELECT r.id,r.kind,CASE r.kind WHEN 'direct' THEN coalesce((SELECT u.name FROM talk_members x JOIN users u ON u.id=x.user_id WHERE x.room_id=r.id AND x.user_id<>$2 LIMIT 1),'Former colleague') ELSE r.name END AS name,r.about,r.closed_at,r.created_at,(SELECT u.name FROM users u WHERE u.id=r.created_by) AS made_by,CASE WHEN r.kind='direct' THEN (SELECT x.read_to FROM talk_members x WHERE x.room_id=r.id AND x.user_id<>$2 LIMIT 1) END AS seen_to FROM talk_rooms r WHERE r.id=$1", room.ID, id.User)
	if err != nil {
		return nil, err
	}
	out["room"], out["member"], out["muted"], out["read_to"], out["edit"] = info, room.Member, room.Muted, room.ReadTo, room.keeper(id)
	out["people"], err = db.List(ctx, s.DB.Sys, "SELECT u.id,u.name,o.name AS role,r.created_by=u.id AS maker FROM talk_members m JOIN talk_rooms r ON r.id=m.room_id JOIN users u ON u.id=m.user_id LEFT JOIN roles o ON o.id=u.role_id WHERE m.room_id=$1 ORDER BY u.name", room.ID)
	return out, err
}

func (s *Server) talkChange(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	var in struct {
		Name, About *string
		Closed      *bool
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	room, err := s.roomOf(r, id)
	if err != nil {
		return nil, err
	}
	if !room.keeper(id) {
		return nil, forbidden()
	}
	if in.Name != nil {
		if *in.Name = strings.TrimSpace(*in.Name); *in.Name == "" || len([]rune(*in.Name)) > 80 {
			return nil, badField("name", "Write a name with at most 80 characters.")
		}
	}
	if in.About != nil && len([]rune(*in.About)) > 300 {
		return nil, badField("about", "At most 300 characters.")
	}
	if _, err = s.DB.Sys.Exec(ctx, "UPDATE talk_rooms SET name=coalesce($2,name),about=coalesce($3,about),closed_at=CASE $4::boolean WHEN true THEN coalesce(closed_at,now()) WHEN false THEN NULL ELSE closed_at END WHERE id=$1", room.ID, in.Name, in.About, in.Closed); err != nil {
		return nil, err
	}
	switch {
	case in.Closed != nil && *in.Closed != (room.Closed != nil):
		err = s.talkInfo(ctx, id, room.ID, id.Name+map[bool]string{true: " closed this room.", false: " opened this room again."}[*in.Closed])
	case in.Name != nil && *in.Name != room.Name:
		err = s.talkInfo(ctx, id, room.ID, id.Name+" changed the name to “"+*in.Name+"”.")
	default:
		s.talkTell(ctx, room.ID, M{"room_changed": true})
	}
	return M{"ok": true}, err
}

func (s *Server) talkAdd(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	var in struct {
		Users []int64
		Old   bool // they may read what was written before
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	room, err := s.roomOf(r, id)
	if err != nil {
		return nil, err
	}
	if room.Kind == "direct" {
		return nil, conflict("This chat is between two people. Make a group to write with more.")
	}
	if !room.Member && !room.keeper(id) || room.Closed != nil {
		return nil, forbidden()
	}
	l, _, err := s.colleagues(ctx, id.Company, in.Users)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Sys.Query(ctx, "WITH n AS (INSERT INTO talk_members(room_id,user_id,company_id,read_to,since) SELECT $1,u,$2,x.m,CASE WHEN $4 OR $5='open' THEN 0 ELSE x.m END FROM unnest($3::bigint[]) u,(SELECT coalesce(max(id),0) AS m FROM talk_messages WHERE room_id=$1) x ON CONFLICT DO NOTHING RETURNING user_id) SELECT u.name FROM n JOIN users u ON u.id=n.user_id ORDER BY u.name", room.ID, id.Company, notNil(l), in.Old, room.Kind)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, badField("users", "Choose somebody who is not here yet.")
	}
	return M{"n": len(names)}, s.talkInfo(ctx, id, room.ID, id.Name+" added "+nameList(names)+".")
}

func notNil(l []int64) []int64 {
	if l == nil {
		return []int64{}
	}
	return l
}

// talkDrop takes a person out, or lets somebody leave.
func (s *Server) talkDrop(r *http.Request, id *Ident) (any, error) {
	ctx, who := r.Context(), atoi(r.PathValue("user"))
	room, err := s.roomOf(r, id)
	if err != nil {
		return nil, err
	}
	if room.Kind == "direct" {
		return nil, conflict("A chat between two people stays. You can mute it.")
	}
	if who != id.User && !room.keeper(id) {
		return nil, forbidden()
	}
	var name string
	if err = s.DB.Sys.QueryRow(ctx, "SELECT u.name FROM talk_members m JOIN users u ON u.id=m.user_id WHERE m.room_id=$1 AND m.user_id=$2", room.ID, who).Scan(&name); err != nil {
		return nil, notFound()
	}
	text := name + " left."
	if who != id.User {
		text = id.Name + " took " + name + " out."
	}
	if _, err = s.DB.Sys.Exec(ctx, "DELETE FROM talk_members WHERE room_id=$1 AND user_id=$2", room.ID, who); err != nil {
		return nil, err
	}
	if err = s.talkInfo(ctx, id, room.ID, text); err != nil {
		return nil, err
	}
	if room.Everyone == 1 && room.Kind == "group" { // the last one closes the door
		_, err = s.DB.Sys.Exec(ctx, "UPDATE talk_rooms SET closed_at=now() WHERE id=$1", room.ID)
	}
	s.Hub.ToUser(who, "talk", M{"room": room.ID, "out": true})
	return M{"ok": true}, err
}

type talkIn struct {
	Body  string
	Reply int64
	Tells []int64
	Link  *struct {
		Res string
		ID  int64
	}
}

func (s *Server) talkSend(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	room, err := s.roomOf(r, id)
	if err != nil {
		return nil, err
	}
	var in talkIn
	var head []byte
	var file io.Reader
	var name, mime string
	var size int64
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		r.Body = http.MaxBytesReader(nil, r.Body, talkMost+1<<20)
		if err = r.ParseMultipartForm(8 << 20); err != nil {
			return nil, badField("file", "A file may have 25 MB.")
		}
		defer r.MultipartForm.RemoveAll()
		if err = json.Unmarshal([]byte(first(r.FormValue("message"), "{}")), &in); err != nil {
			return nil, bad("The message could not be read.")
		}
		f, h, err := r.FormFile("file")
		if err != nil {
			return nil, badField("file", "Choose a file.")
		}
		defer f.Close()
		if _, files, err := s.talkRules(ctx, id); err != nil {
			return nil, err
		} else if !files {
			return nil, badField("file", "Your company does not allow files in this chat.")
		}
		name, size = cleanName(h.Filename), h.Size
		if size > talkMost || size == 0 || badFile.MatchString(name) {
			return nil, badField("file", "Send files of at most 25 MB. Programs cannot be sent.")
		}
		head = make([]byte, 512)
		n, _ := io.ReadFull(f, head)
		mime = fileMime(h.Header.Get("Content-Type"), head[:n])
		if _, err = f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		file = f
	} else if err = body(r, &in); err != nil {
		return nil, err
	}
	if !room.Member {
		return nil, &Err{403, "join", "Join the room before you write in it.", ""}
	}
	if room.Closed != nil {
		return nil, conflict("This room is closed.")
	}
	if in.Body = strings.TrimSpace(in.Body); len([]rune(in.Body)) > 8000 {
		return nil, badField("body", "At most 8,000 characters.")
	}
	var res, title string
	var row *int64
	if in.Link != nil {
		if title, err = s.talkTitle(r, id, in.Link.Res, in.Link.ID); err != nil {
			return nil, err
		}
		res, row = in.Link.Res, &in.Link.ID
	}
	if in.Body == "" && file == nil && row == nil {
		return nil, badField("body", "Write something.")
	}
	if in.Reply > 0 {
		var ok bool
		if s.DB.Sys.QueryRow(ctx, "SELECT true FROM talk_messages WHERE id=$1 AND room_id=$2 AND id>$3", in.Reply, room.ID, room.Since).Scan(&ok) != nil {
			in.Reply = 0
		}
	}
	all := s.talkMembers(ctx, room.ID)
	tells := slices.DeleteFunc(notNil(in.Tells), func(u int64) bool { return u != 0 && !slices.Contains(all, u) || u == id.User })
	if room.Kind == "direct" {
		tells = []int64{}
	}
	var n int64
	var token *string
	if err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO talk_messages(company_id,room_id,user_id,who,body,reply_to,tells,link_res,link_id,link_title,file_name,file_mime,file_size,token) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,CASE WHEN $13::bigint>0 THEN replace(gen_random_uuid()::text||gen_random_uuid()::text,'-','') END) RETURNING id,token`,
			id.Company, room.ID, id.User, id.Name, in.Body, null(in.Reply), tells, res, row, cutRunes(title, 200), name, mime, size).Scan(&n, &token); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE talk_rooms SET last_at=now() WHERE id=$1", room.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE talk_members SET read_to=$3 WHERE room_id=$1 AND user_id=$2", room.ID, id.User, n); err != nil {
			return err
		}
		if token != nil {
			if err := os.MkdirAll(s.Cfg.MediaDir, 0o750); err != nil {
				return err
			}
			return keepFile(s.mediaPath(*token), file)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	s.talkTell(ctx, room.ID, M{"id": n})
	quiet := map[int64]bool{}
	rows, err := s.DB.Sys.Query(ctx, "SELECT user_id FROM talk_members WHERE room_id=$1 AND muted", room.ID)
	if err == nil {
		l, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
		for _, u := range l {
			quiet[u] = true
		}
	}
	short := cutRunes(strings.Join(strings.Fields(first(in.Body, name, title)), " "), 120)
	for _, u := range all {
		named := slices.Contains(tells, u) || slices.Contains(tells, 0)
		if u == id.User || !named && (quiet[u] || room.Kind != "direct") {
			continue
		}
		text := id.Name + ": " + short
		if room.Kind != "direct" {
			text = id.Name + " in " + room.Name + ": " + short
		}
		s.Hub.ToUser(u, "notice", M{"text": text, "path": "/team-chat/" + itoa(room.ID), "talk": room.ID})
	}
	return M{"id": n}, nil
}

// talkTitle names a record in a message. Only who may see the record can point to it.
func (s *Server) talkTitle(r *http.Request, id *Ident, res string, n int64) (title string, err error) {
	table, words, perm, mod, where := "", "", "", "", ""
	if isOwnType(res) {
		if x := s.resOf(r.Context(), id, res); x != nil {
			table, words, perm, mod, where = x.Table, "t.title", x.View, "crm", x.Where
		}
	} else if x, ok := talkLinks[res]; ok {
		table, words, perm, mod = x.Table, x.Title, x.Perm, x.Mod
		if y := resources[res]; y != nil {
			perm, where = y.View, y.Where
			if !id.hasRes(y) {
				return "", forbidden()
			}
		}
	}
	if table == "" {
		return "", badField("link", "This cannot be shown in a message.")
	}
	if mod != "" && !id.moduleOn(mod) || !id.Can(perm) {
		return "", forbidden()
	}
	q := "SELECT coalesce(" + words + ",'') FROM " + table + " t WHERE t.id=$1"
	if where != "" {
		q += " AND " + where
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error { return tx.QueryRow(r.Context(), q, n).Scan(&title) })
	if errors.Is(err, pgx.ErrNoRows) {
		err = notFound()
	}
	return first(strings.TrimSpace(title), "Without a name"), err
}

// talkSay writes for an automation into an open room, with the contact it is about.
func (s *Server) talkSay(ctx context.Context, company, room, contact int64, text string) error {
	if text = strings.TrimSpace(text); text == "" {
		return errors.New("there is nothing to write")
	}
	var ok bool
	if s.DB.Sys.QueryRow(ctx, "SELECT c.talk_on FROM talk_rooms r JOIN companies c ON c.id=r.company_id WHERE r.id=$1 AND r.company_id=$2 AND r.kind='open' AND r.closed_at IS NULL", room, company).Scan(&ok) != nil {
		return errors.New("this room of the team chat no longer exists")
	} else if !ok {
		return errors.New("the team chat is off")
	}
	var n int64
	err := s.DB.Sys.QueryRow(ctx, "WITH r AS (UPDATE talk_rooms SET last_at=now() WHERE id=$2), k AS (SELECT id,coalesce(nullif(name,''),nullif(phone,''),email,'Contact') AS name FROM contacts WHERE id=$4 AND company_id=$1) INSERT INTO talk_messages(company_id,room_id,who,body,link_res,link_id,link_title) SELECT $1,$2,'Automation',$3,CASE WHEN k.id IS NULL THEN '' ELSE 'contacts' END,k.id,coalesce(k.name,'') FROM (SELECT 1) o LEFT JOIN k ON true RETURNING id", company, room, cutRunes(text, 8000), contact).Scan(&n)
	s.talkTell(ctx, room, M{"id": n})
	return err
}

// talkTick sends one email about messages that wait for somebody who is not here. The next one comes only after they have read these.
func (s *Server) talkTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `SELECT b.user_id,b.company_id,b.room_id,max(m.id),count(*),max(CASE r.kind WHEN 'direct' THEN coalesce(w.name,m.who) ELSE r.name END),r.kind
		FROM talk_members b JOIN talk_rooms r ON r.id=b.room_id AND r.closed_at IS NULL JOIN companies c ON c.id=b.company_id AND c.talk_on AND c.status IN ('active','trial') JOIN talk_messages m ON m.room_id=b.room_id AND m.id>b.read_to AND m.id>b.since AND m.user_id IS DISTINCT FROM b.user_id AND m.kind='text' AND m.deleted_at IS NULL LEFT JOIN users w ON w.id=m.user_id
		WHERE b.mailed_to<=b.read_to AND (r.kind='direct' AND NOT b.muted OR b.user_id=ANY(m.tells) OR 0=ANY(m.tells)) AND m.at>now()-interval '2 days' GROUP BY b.user_id,b.company_id,b.room_id,r.kind HAVING min(m.at)<now()-interval '10 minutes'`)
	if err != nil {
		slog.Error("team chat", "err", err)
		return
	}
	type one struct {
		User, Company, Room, Last int64
		N                         int
		Name, Kind                string
	}
	l, err := pgx.CollectRows(rows, pgx.RowToStructByPos[one])
	if err != nil {
		slog.Error("team chat", "err", err)
	}
	for _, x := range l {
		if s.Hub.Online(x.User) { // they see the number in the menu
			continue
		}
		if _, err := s.DB.Sys.Exec(ctx, "UPDATE talk_members SET mailed_to=$3 WHERE room_id=$1 AND user_id=$2", x.Room, x.User, x.Last); err != nil {
			continue
		}
		text := x.Name + " wrote to you"
		if x.Kind != "direct" {
			text = "You were named in " + x.Name
		}
		if x.N > 1 {
			text += fmt.Sprintf(", %d messages", x.N)
		}
		s.tellPeople(ctx, x.Company, []int64{x.User}, "talk", text, "Read it", "/team-chat/"+itoa(x.Room))
	}
}
