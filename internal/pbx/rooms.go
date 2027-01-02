package pbx

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/haroon218/call-b/internal/ari"
	"github.com/haroon218/call-b/internal/safe"
)

// room is a conference that is going on. It exists from the first person to the last. Engine.roomMu guards all of it.
type room struct {
	id, company int64
	bridge      string
	since       time.Time
	people      map[int64]*guest // by call, or less than zero: by the person of a video meeting
	locked      bool
	rec         string
	video       int64 // the video room that leads here
	meeting     int64 // the row of this meeting, once somebody came with a browser
	peak        int
}

type guest struct {
	call  *Call // nil for somebody in a browser
	leg   *Leg
	web   *VideoPerson
	user  int64
	name  string
	since time.Time
	muted bool
	talks bool
}

type GuestView struct {
	Call  int64     `json:"call_id"` // less than zero: somebody in a browser
	Video bool      `json:"video,omitempty"`
	User  int64     `json:"user_id"`
	Name  string    `json:"name"`
	Phone string    `json:"phone"`
	Since time.Time `json:"since"`
	Muted bool      `json:"muted"`
}

type RoomView struct {
	ID        int64       `json:"id"`
	Name      string      `json:"name"`
	Number    string      `json:"number"`
	Max       int         `json:"max_people"`
	Pin       bool        `json:"has_pin"`
	Locked    bool        `json:"locked"`
	Recording bool        `json:"recording"`
	Since     *time.Time  `json:"since"`
	People    []GuestView `json:"people"`
}

type roomInfo struct {
	id                int64
	name, number, pin string
	max               int
	record            bool
	video             int64
}

func (e *Engine) roomInfo(company, id int64) *roomInfo {
	x := &roomInfo{id: id}
	if id < 0 { // a video room without a conference room
		if e.DB.Sys.QueryRow(e.ctx, "SELECT name,max_people,record,id FROM video_rooms WHERE id=$1 AND company_id=$2 AND enabled AND room_id IS NULL", -id, company).Scan(&x.name, &x.max, &x.record, &x.video) != nil {
			return nil
		}
		return x
	}
	if e.DB.Sys.QueryRow(e.ctx, `SELECT r.name,r.number,r.pin,greatest(r.max_people,coalesce(v.max_people,0)),r.record_calls OR coalesce(v.record,false),coalesce(v.id,0)
		FROM conference_rooms r LEFT JOIN video_rooms v ON v.room_id=r.id AND v.enabled WHERE r.id=$1 AND r.company_id=$2 AND r.enabled`, id, company).Scan(&x.name, &x.number, &x.pin, &x.max, &x.record, &x.video) != nil {
		return nil
	}
	return x
}

// toRoom puts the caller into a conference room until they leave, are sent away or moved.
func (e *Engine) toRoom(c *Call, id int64) error {
	x := e.roomInfo(c.Company, id)
	if x == nil {
		return errors.New("conference room not found")
	}
	if err := e.answer(c, c.cust); err != nil {
		return err
	}
	if x.pin != "" && c.Dir == "inbound" {
		if ok, err := e.askPin(c, x.pin); !ok {
			return err
		}
	}
	r, refuse := e.enterRoom(c, x)
	if refuse != "" {
		c.log(e, "room_refused", map[string]any{"room": x.name, "reason": refuse})
		e.play(c.cust.ctx, c.cust, []string{"sound:" + refuse}, "")
		return nil
	}
	e.ARI.Post(e.ctx, "/channels/"+c.cust.ID+"/variable", Q{"variable": "TALK_DETECT(set)", "value": "600,256"}) // who speaks is marked in a video meeting
	begin := time.Now()
	c.mu.Lock()
	if c.starter != 0 {
		c.user, c.left, c.name = c.starter, false, x.name
	}
	if c.connected.IsZero() {
		c.connected = begin
	}
	c.room, c.roomName = id, x.name
	c.mu.Unlock()
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET connected_at=coalesce(connected_at,now()) WHERE id=$1", c.ID)
	c.log(e, "room_joined", map[string]any{"room": x.name})
	c.setStatus(e, "talking")
	defer func() {
		e.leaveRoom(c, r)
		e.ARI.Post(e.ctx, "/channels/"+c.cust.ID+"/variable", Q{"variable": "TALK_DETECT(remove)"})
		c.mu.Lock()
		c.talk += time.Since(begin)
		c.room, c.roomName = 0, ""
		c.mu.Unlock()
		c.log(e, "room_left", map[string]any{"room": x.name})
		e.touch(c.Company)
	}()
	star := false
	for {
		select {
		case <-c.cust.Done():
			c.by("customer")
			return errHangup
		case d := <-c.cust.digits: // *6 switches the own microphone
			if star && d == "6" {
				e.muteGuest(r, c.ID, nil)
			}
			star = d == "*"
		case m := <-c.cmds:
			switch m.op {
			case "hangup":
				m.reply <- nil
				c.by("agent")
				return errHangup
			case "transfer":
				m.reply <- nil
				c.log(e, "transferred", map[string]any{"to": m.dest, "kind": "blind", "by": m.user})
				return moved{m.dest}
			case "kick":
				m.reply <- nil
				c.by("supervisor")
				return errHangup
			default:
				m.reply <- errors.New("not possible in a conference room")
			}
		}
	}
}

func (e *Engine) askPin(c *Call, pin string) (bool, error) {
	x := &callIO{e: e, c: c}
	for range 3 {
		first, err := e.play(c.cust.ctx, c.cust, []string{"sound:conf-getpin"}, "0123456789")
		if err != nil {
			return false, err
		}
		got := first
		if len(got) < len(pin) {
			more, err := x.Digits(c.cust.ctx, len(pin)-len(got), 6*time.Second)
			if err != nil {
				return false, err
			}
			got += more
		}
		if got == pin {
			return true, nil
		}
		e.play(c.cust.ctx, c.cust, []string{"sound:conf-invalidpin"}, "")
	}
	c.log(e, "room_refused", map[string]any{"reason": "conf-invalidpin"})
	return false, nil
}

// enterRoom opens the room if needed and adds the caller. The second result is the sound that explains a refusal.
func (e *Engine) enterRoom(c *Call, x *roomInfo) (*room, string) {
	c.mu.Lock()
	g := &guest{call: c, leg: c.cust, user: c.starter, name: c.name, since: time.Now()}
	c.mu.Unlock()
	return e.enter(c.Company, c.ID, g, x)
}

func (e *Engine) enter(company, key int64, g *guest, x *roomInfo) (*room, string) {
	e.roomMu.Lock()
	defer e.roomMu.Unlock()
	r := e.rooms[x.id]
	if r == nil {
		r = &room{id: x.id, company: company, bridge: newID("sy-"), since: time.Now(), people: map[int64]*guest{}, video: x.video}
		typ := "mixing,dtmf_events"
		if x.video != 0 { // everybody gets the picture of everybody else, with the name of the channel it comes from
			typ += ",video_sfu,sdp_label"
		}
		if e.ARI.Post(e.ctx, "/bridges/"+r.bridge, Q{"type": typ, "name": fmt.Sprintf("sy-room-%d", x.id)}) != nil {
			return nil, "conf-invalid"
		}
		e.rooms[x.id] = r
	}
	screen := g.web != nil && g.web.Screen != 0
	switch {
	case screen:
	case r.locked && (g.web == nil || !g.web.Host):
		return nil, "conf-locked"
	case r.count() >= x.max:
		return nil, "conf-full"
	}
	if r.count() == 1 {
		e.ARI.Delete(e.ctx, "/bridges/"+r.bridge+"/moh", nil)
	}
	if err := e.ARI.Post(e.ctx, "/bridges/"+r.bridge+"/addChannel", Q{"channel": g.leg.ID}); err != nil {
		e.settleRoom(r)
		return nil, "conf-invalid"
	}
	r.people[key] = g
	r.peak = max(r.peak, r.count())
	if r.video != 0 {
		e.meetingJoin(r, g, key)
	}
	if r.rec == "" && x.record && r.count() == 1 && !screen {
		r.rec = e.recordRoom(r)
	}
	if r.alone() {
		e.ARI.Post(e.ctx, "/bridges/"+r.bridge+"/moh", nil)
	} else if g.web == nil && r.meeting == 0 {
		e.ARI.Post(e.ctx, "/bridges/"+r.bridge+"/play", Q{"media": "sound:beep"})
	}
	return r, ""
}

// count is how many people are in the room. A shared screen is nobody.
func (r *room) count() (n int) {
	for _, g := range r.people {
		if g.web == nil || g.web.Screen == 0 {
			n++
		}
	}
	return
}

// alone is true when one person waits at a phone. Somebody in a browser sees that nobody is there, and needs no music.
func (r *room) alone() bool {
	for _, g := range r.people {
		if g.web != nil {
			return false
		}
	}
	return len(r.people) == 1
}

// recordRoom keeps the sound of a room, with the video meeting or with one of the calls in it.
func (e *Engine) recordRoom(r *room) string {
	if r.meeting != 0 {
		return e.recordMeeting(r)
	}
	for _, g := range r.people {
		if g.call != nil {
			return e.record(g.call, r.bridge)
		}
	}
	return ""
}

func (e *Engine) leaveRoom(c *Call, r *room) { e.walkOut(c.ID, r) }

func (e *Engine) walkOut(key int64, r *room) {
	e.roomMu.Lock()
	defer e.roomMu.Unlock()
	g := r.people[key]
	if g == nil {
		return
	}
	delete(r.people, key)
	if g.leg.Alive() {
		e.ARI.Post(e.ctx, "/bridges/"+r.bridge+"/removeChannel", Q{"channel": g.leg.ID})
	}
	if r.meeting != 0 {
		e.meetingLeft(r, g, key)
	}
	e.settleRoom(r)
}

// settleRoom closes an empty room, and plays music to someone who is alone. The caller holds roomMu.
func (e *Engine) settleRoom(r *room) {
	if r.count() == 0 {
		for _, g := range r.people { // the screen of somebody who has gone
			go func() {
				defer safe.Catch()
				e.hangup(g.leg)
			}()
		}
		if r.rec != "" {
			e.ARI.Post(e.ctx, "/recordings/live/"+r.rec+"/stop", nil)
		}
		e.ARI.Delete(e.ctx, "/bridges/"+r.bridge, nil)
		if e.rooms[r.id] == r {
			delete(e.rooms, r.id)
		}
		if r.meeting != 0 {
			e.meetingOver(r)
		}
	} else if r.alone() {
		e.ARI.Post(e.ctx, "/bridges/"+r.bridge+"/moh", nil)
	}
}

// muteGuest sets the microphone of one person, or switches it when on is nil.
func (e *Engine) muteGuest(r *room, call int64, on *bool) error {
	e.roomMu.Lock()
	defer e.roomMu.Unlock()
	g := r.people[call]
	if g == nil {
		return errors.New("this person has left the room")
	}
	want := !g.muted
	if on != nil {
		want = *on
	}
	var err error
	if want {
		err = e.ARI.Post(e.ctx, "/channels/"+g.leg.ID+"/mute", Q{"direction": "in"})
	} else {
		err = e.ARI.Delete(e.ctx, "/channels/"+g.leg.ID+"/mute", Q{"direction": "in"})
	}
	if err != nil && !ari.Gone(err) {
		return errors.New("the phone system did not do this")
	}
	g.muted = want
	e.VideoTouch(r.video)
	e.touch(r.company)
	return nil
}

// RoomAct is what the host of a room can do: mute, unmute, kick (one person), lock, unlock, record, end, invite.
func (e *Engine) RoomAct(company, id, by int64, op string, call int64, d Dest) error {
	x := e.roomInfo(company, id)
	if x == nil {
		return errors.New("this conference room does not exist")
	}
	if op == "invite" {
		return e.invite(company, x, by, d)
	}
	e.roomMu.Lock()
	r := e.rooms[id]
	if r == nil {
		e.roomMu.Unlock()
		return errors.New("nobody is in this room")
	}
	calls, legs := []*Call{}, []*Leg{}
	for key, g := range r.people {
		switch {
		case op != "end" && key != call && (g.web == nil || g.web.Screen != -call):
		case g.call != nil:
			calls = append(calls, g.call)
		default:
			g.web.sent = op == "kick" || op == "end"
			legs = append(legs, g.leg)
		}
	}
	switch op {
	case "lock", "unlock":
		r.locked = op == "lock"
	case "record":
		if r.rec != "" {
			e.ARI.Post(e.ctx, "/recordings/live/"+r.rec+"/stop", nil)
			r.rec = ""
			break
		}
		r.rec = e.recordRoom(r)
	}
	e.roomMu.Unlock()
	switch op {
	case "lock", "unlock", "record":
		e.VideoTouch(r.video)
		e.touch(company)
		return nil
	case "mute", "unmute":
		on := op == "mute"
		return e.muteGuest(r, call, &on)
	case "kick", "end":
		if len(calls)+len(legs) == 0 {
			return errors.New("this person has left the room")
		}
		for _, l := range legs {
			e.hangup(l)
		}
		for _, c := range calls {
			if err := e.Command(c, cmd{op: "kick", user: by}); err != nil && op == "kick" {
				return err
			}
		}
		return nil
	}
	return errors.New("unknown action")
}

// invite calls someone and brings them into the room when they answer.
func (e *Engine) invite(company int64, x *roomInfo, by int64, d Dest) error {
	if !e.Online() {
		return ErrOffline
	}
	notice := func(t string) { e.Hub.ToUser(by, "notice", map[string]any{"text": t}) }
	to := Dest{Type: "room", ID: x.id}
	switch d.Type {
	case "extension", "user":
		p := e.destExt(company, d)
		if p == nil {
			return errors.New("this person has no extension")
		}
		if !e.connected(p) {
			return errors.New("the phone of " + p.Name + " is not connected")
		}
		if e.taken(p.User) {
			return errors.New(p.Name + " is on a call")
		}
		go e.guard(func() {
			l := e.originate(origin{endpoint: e.line(p), callerID: fmt.Sprintf(`"%s" <%s>`, safeName(x.name), cmp.Or(x.number, "0")), account: company, timeout: 30})
			select {
			case <-l.up:
			case <-l.Done():
				notice(p.Name + " did not answer.")
				return
			}
			e.startInside(l, p, "room", cmp.Or(x.number, x.name), to)
		})
	case "number":
		if err := e.checkDest(company, d); err != nil {
			return err
		}
		if co, err := e.company(company); err != nil || e.liveCalls(company) >= co.MaxChannels {
			return errors.New("all lines of your plan are in use")
		}
		c, err := e.newCall(company, "outbound", "room", cmp.Or(x.number, x.name), d.Number)
		if err != nil {
			return err
		}
		go e.guard(func() {
			e.matchContact(c)
			c.setStatus(e, "dialing")
			l, err := e.dialOut(e.ctx, c, d.Number, "", 40)
			if err != nil {
				notice(d.Number + ": " + err.Error())
				e.finish(c, "system")
				return
			}
			c.cust = l
			e.route(c, to)
		})
	default:
		return errors.New("choose whom to invite")
	}
	return nil
}

// startInside takes a colleague's phone into a queue, a group, a room or along the forwarding of someone.
func (e *Engine) startInside(l *Leg, x *Ext, source, dialed string, in Dest) {
	c, err := e.newCall(x.Company, "internal", source, x.Number, dialed)
	if err != nil {
		e.hangup(l)
		return
	}
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET linkedid=$2, agent_id=nullif($3,0) WHERE id=$1", c.ID, l.ID, x.User)
	c.log(e, "dialed", map[string]any{"by": x.Number, "number": dialed})
	c.cust, c.name, c.starter = l, x.Name, x.User
	e.setBusy(x.User, c.ID, true)
	defer e.setBusy(x.User, c.ID, false)
	e.answer(c, l)
	e.route(c, in)
}

// roomViews lists the rooms of a company with the people in them.
func (e *Engine) roomViews(company int64) []RoomView {
	out := []RoomView{}
	rows, err := e.DB.Sys.Query(e.ctx, "SELECT id,name,number,max_people,pin<>'' FROM conference_rooms WHERE company_id=$1 AND enabled ORDER BY name,id", company)
	if err != nil {
		return out
	}
	for rows.Next() {
		v := RoomView{People: []GuestView{}}
		if rows.Scan(&v.ID, &v.Name, &v.Number, &v.Max, &v.Pin) == nil {
			out = append(out, v)
		}
	}
	rows.Close()
	e.roomMu.Lock()
	defer e.roomMu.Unlock()
	for i := range out {
		r := e.rooms[out[i].ID]
		if r == nil {
			continue
		}
		out[i].Locked, out[i].Recording = r.locked, r.rec != ""
		t := r.since
		out[i].Since = &t
		for key, g := range r.people {
			if g.web != nil {
				if g.web.Screen == 0 {
					out[i].People = append(out[i].People, GuestView{key, true, g.user, g.name, "", g.since, g.muted})
				}
				continue
			}
			phone := g.call.Outside()
			if g.user != 0 {
				phone = g.call.From
			}
			out[i].People = append(out[i].People, GuestView{g.call.ID, false, g.user, cmp.Or(g.name, phone), phone, g.since, g.muted})
		}
		slices.SortFunc(out[i].People, func(a, b GuestView) int { return a.Since.Compare(b.Since) })
	}
	return out
}
