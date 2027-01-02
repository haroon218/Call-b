package pbx

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/ari"
	"github.com/haroon218/call-b/internal/provision"
	"github.com/haroon218/call-b/internal/safe"
	"github.com/jackc/pgx/v5"
)

// Video meetings. Everybody comes with a browser and a sign-in for this one time, or by phone when the room is also a conference room.
// Asterisk mixes the sound, and passes the picture of everybody on to everybody else. The name of the channel tells the browser whose picture it is.

// VideoPerson is somebody in a browser. A shared screen comes in as a person of its own, because it is a second picture.
type VideoPerson struct {
	ID, Room, Company, User, Contact int64
	Name                             string
	Host                             bool
	Screen                           int64 // whose screen this is
	mic, cam, hand, sent             bool
}

// VideoGuest is what the others see of somebody.
type VideoGuest struct {
	ID      int64     `json:"id"` // less than zero: a call
	Name    string    `json:"name"`
	User    int64     `json:"user_id,omitempty"`
	Host    bool      `json:"host,omitempty"`
	Channel string    `json:"channel"`
	Screen  int64     `json:"screen_of,omitempty"`
	Phone   bool      `json:"phone,omitempty"`
	Mic     bool      `json:"mic"`
	Cam     bool      `json:"cam"`
	Hand    bool      `json:"hand,omitempty"`
	Talks   bool      `json:"talks,omitempty"`
	Muted   bool      `json:"muted,omitempty"` // by the host
	Since   time.Time `json:"since"`
}

// VideoState is a room as everybody in it sees it.
type VideoState struct {
	Meeting   int64        `json:"meeting_id,omitempty"`
	Since     *time.Time   `json:"since,omitempty"`
	Locked    bool         `json:"locked"`
	Recording bool         `json:"recording"`
	People    []VideoGuest `json:"people"`
}

// VideoEndpoint is the name of the sign-in of one person.
func VideoEndpoint(id int64) string { return fmt.Sprintf("v%d", id) }

// videoRooms knows who waits for news of a room.
type videoNews struct {
	rev  int64
	wake chan struct{}
}

// VideoTouch tells everybody in a room that something has changed.
func (e *Engine) VideoTouch(room int64) {
	if room == 0 {
		return
	}
	e.videoMu.Lock()
	defer e.videoMu.Unlock()
	n := e.videoNews[room]
	if n == nil {
		n = &videoNews{rev: time.Now().UnixMilli(), wake: make(chan struct{})}
		e.videoNews[room] = n
	}
	n.rev++
	close(n.wake)
	n.wake = make(chan struct{})
}

// VideoWait comes back when the room has changed since rev, or after a while.
func (e *Engine) VideoWait(ctx context.Context, room, rev int64, most time.Duration) int64 {
	t := time.NewTimer(most)
	defer t.Stop()
	for {
		e.videoMu.Lock()
		n := e.videoNews[room]
		if n == nil {
			n = &videoNews{rev: time.Now().UnixMilli(), wake: make(chan struct{})}
			e.videoNews[room] = n
		}
		now, wake := n.rev, n.wake
		e.videoMu.Unlock()
		if now != rev {
			return now
		}
		select {
		case <-wake:
		case <-t.C:
			return now
		case <-ctx.Done():
			return now
		case <-e.ctx.Done():
			return now
		}
	}
}

// videoRoom finds the meeting that goes on in a video room. The caller holds roomMu.
func (e *Engine) videoRoom(id int64) *room {
	for _, r := range e.rooms {
		if r.video == id && id != 0 {
			return r
		}
	}
	return nil
}

// Video says who is in a video room.
func (e *Engine) Video(id int64) (v VideoState) {
	v.People = []VideoGuest{}
	e.roomMu.Lock()
	defer e.roomMu.Unlock()
	r := e.videoRoom(id)
	if r == nil {
		return
	}
	t := r.since
	v.Meeting, v.Since, v.Locked, v.Recording = r.meeting, &t, r.locked, r.rec != ""
	for key, g := range r.people {
		x := VideoGuest{ID: -key, Name: g.name, User: g.user, Channel: g.leg.ID, Muted: g.muted, Talks: g.talks, Since: g.since}
		if w := g.web; w != nil {
			x.Host, x.Screen, x.Mic, x.Cam, x.Hand = w.Host, w.Screen, w.mic && !g.muted, w.cam, w.hand
		} else {
			x.Phone, x.Mic = true, !g.muted
			if x.Name == "" {
				x.Name = g.call.Outside()
			}
		}
		v.People = append(v.People, x)
	}
	slices.SortFunc(v.People, func(a, b VideoGuest) int { return a.Since.Compare(b.Since) })
	return
}

// VideoLive is how many people are in every video room of a company now.
func (e *Engine) VideoLive(company int64) map[int64]int {
	out := map[int64]int{}
	e.roomMu.Lock()
	defer e.roomMu.Unlock()
	for _, r := range e.rooms {
		if r.company == company && r.video != 0 {
			out[r.video] = r.count()
		}
	}
	return out
}

// VideoSet is what somebody does with their own microphone, camera and hand.
func (e *Engine) VideoSet(id, person int64, mic, cam, hand *bool) {
	e.roomMu.Lock()
	r := e.videoRoom(id)
	if r == nil || r.people[-person] == nil || r.people[-person].web == nil {
		e.roomMu.Unlock()
		return
	}
	w, was := r.people[-person].web, *r.people[-person].web
	for _, x := range []struct {
		to   *bool
		from *bool
	}{{&w.mic, mic}, {&w.cam, cam}, {&w.hand, hand}} {
		if x.from != nil {
			*x.to = *x.from
		}
	}
	same := was == *w
	e.roomMu.Unlock()
	if !same {
		e.VideoTouch(id)
	}
}

// VideoHost makes somebody in the room a host too.
func (e *Engine) VideoHost(id, person int64) {
	e.roomMu.Lock()
	if r := e.videoRoom(id); r != nil && r.people[-person] != nil && r.people[-person].web != nil {
		r.people[-person].web.Host = true
	}
	e.roomMu.Unlock()
	e.VideoTouch(id)
}

// VideoLeave sends somebody out who closes the page without hanging up.
func (e *Engine) VideoLeave(id, person int64) {
	e.roomMu.Lock()
	var l *Leg
	if r := e.videoRoom(id); r != nil && r.people[-person] != nil {
		l = r.people[-person].leg
	}
	e.roomMu.Unlock()
	if l != nil {
		e.hangup(l)
	}
}

// VideoSpeak gives somebody back the microphone that a host took. Only they themselves do this.
func (e *Engine) VideoSpeak(id, person int64) {
	e.roomMu.Lock()
	r, off := e.videoRoom(id), false
	if r != nil && r.people[-person] != nil {
		off = r.people[-person].muted
	}
	e.roomMu.Unlock()
	if off {
		no := false
		e.muteGuest(r, -person, &no)
	}
}

// talks notes who speaks. Asterisk listens, so it is right for everybody, also for phones.
func (e *Engine) talks(channel string, on bool) {
	e.roomMu.Lock()
	id := int64(0)
	for _, r := range e.rooms {
		for _, g := range r.people {
			if g.leg.ID == channel && g.talks != on {
				g.talks, id = on, r.video
			}
		}
	}
	e.roomMu.Unlock()
	e.VideoTouch(id)
}

// fromVideo handles the browser of somebody who comes into a video room.
func (e *Engine) fromVideo(l *Leg, _ *ari.Channel) {
	w := &VideoPerson{ID: atoi(strings.TrimPrefix(l.Endpoint, "v"))}
	defer e.hangup(l)
	defer provision.Remove(e.ctx, e.DB.Sys, VideoEndpoint(w.ID))
	var room *int64
	var of, user, contact *int64
	// A sign-in is good for one time. Whoever comes a second time with it is turned away.
	if err := e.DB.Sys.QueryRow(e.ctx, `UPDATE video_people p SET state='in',seen_at=now() FROM video_rooms v WHERE p.id=$1 AND p.state='ready' AND v.id=p.room_id AND v.enabled
		RETURNING p.company_id,v.id,v.room_id,p.name,p.host,p.of_id,p.user_id,p.contact_id`, w.ID).Scan(&w.Company, &w.Room, &room, &w.Name, &w.Host, &of, &user, &contact); err != nil {
		return
	}
	id := -w.Room
	if room != nil {
		id = *room
	}
	for to, from := range map[*int64]*int64{&w.Screen: of, &w.User: user, &w.Contact: contact} {
		if from != nil {
			*to = *from
		}
	}
	gone := func(state string) {
		e.DB.Sys.Exec(e.ctx, "UPDATE video_people SET state=$2,left_at=now(),seconds=coalesce(extract(epoch FROM now()-joined_at)::int,0) WHERE id=$1", w.ID, state)
		e.VideoTouch(w.Room)
	}
	x := e.roomInfo(w.Company, id)
	if x == nil || e.ARI.Post(e.ctx, "/channels/"+l.ID+"/answer", nil) != nil {
		gone("left")
		return
	}
	l.markUp()
	select { // the browser and Asterisk agree on the keys first, or the new pictures of the others come too early
	case <-time.After(150 * time.Millisecond):
	case <-l.Done():
	}
	if !l.Alive() {
		gone("left")
		return
	}
	if w.Screen == 0 {
		e.ARI.Post(e.ctx, "/channels/"+l.ID+"/variable", Q{"variable": "TALK_DETECT(set)", "value": "600,256"})
	}
	w.mic, w.cam = true, true
	r, refuse := e.enter(w.Company, -w.ID, &guest{leg: l, web: w, user: w.User, name: w.Name, since: time.Now()}, x)
	if refuse != "" {
		gone(map[string]string{"conf-locked": "refused", "conf-full": "refused"}[refuse] + map[bool]string{true: "left"}[refuse == "conf-invalid"])
		return
	}
	e.touch(w.Company)
	<-l.Done()
	e.walkOut(-w.ID, r)
	gone(map[bool]string{true: "sent", false: "left"}[w.sent])
	e.touch(w.Company)
}

// meetingJoin writes down that somebody came. The caller holds roomMu.
func (e *Engine) meetingJoin(r *room, g *guest, key int64) {
	if r.meeting == 0 {
		if g.web == nil || g.web.Screen != 0 { // a conference of phones alone is no video meeting
			return
		}
		if e.DB.Sys.QueryRow(e.ctx, `INSERT INTO video_meetings(company_id,room_id,contact_id,user_id) SELECT company_id,id,contact_id,owner_id FROM video_rooms WHERE id=$1 RETURNING id`, r.video).Scan(&r.meeting) != nil {
			return
		}
		e.DB.Sys.Exec(e.ctx, "UPDATE video_chat SET meeting_id=$2 WHERE room_id=$1 AND meeting_id IS NULL AND at>now()-interval '1 hour'", r.video, r.meeting)
		for k, x := range r.people {
			if x.call != nil && k != key {
				e.phoneJoin(r, x)
			}
		}
	}
	if g.web != nil {
		e.DB.Sys.Exec(e.ctx, "UPDATE video_people SET meeting_id=$2,joined_at=now() WHERE id=$1", g.web.ID, r.meeting)
		if g.web.Contact != 0 {
			e.DB.Sys.Exec(e.ctx, "UPDATE video_meetings SET contact_id=coalesce(contact_id,$2) WHERE id=$1", r.meeting, g.web.Contact)
		}
		if g.web.Host && g.web.User != 0 {
			e.DB.Sys.Exec(e.ctx, "UPDATE video_meetings SET user_id=coalesce(user_id,$2) WHERE id=$1", r.meeting, g.web.User)
		}
	} else {
		e.phoneJoin(r, g)
	}
	e.DB.Sys.Exec(e.ctx, "UPDATE video_meetings SET people=greatest(people,$2) WHERE id=$1", r.meeting, r.count())
	e.VideoTouch(r.video)
}

func (e *Engine) phoneJoin(r *room, g *guest) {
	name := g.name
	if name == "" {
		name = g.call.Outside()
	}
	e.DB.Sys.Exec(e.ctx, "INSERT INTO video_people(company_id,room_id,meeting_id,kind,name,user_id,contact_id,call_id,state,joined_at) SELECT $1,$2,$3,'phone',$4,nullif($5::bigint,0),c.contact_id,c.id,'in',now() FROM calls c WHERE c.id=$6",
		r.company, r.video, r.meeting, name, g.user, g.call.ID)
}

func (e *Engine) meetingLeft(r *room, g *guest, key int64) {
	if g.call != nil {
		e.DB.Sys.Exec(e.ctx, "UPDATE video_people SET state='left',left_at=now(),seconds=extract(epoch FROM now()-joined_at)::int WHERE meeting_id=$1 AND call_id=$2 AND state='in'", r.meeting, g.call.ID)
	} else if g.web.Screen == 0 {
		for _, x := range r.people { // the screen goes with the person
			if x.web != nil && x.web.Screen == -key {
				go func() {
					defer safe.Catch()
					e.hangup(x.leg)
				}()
			}
		}
	}
	e.VideoTouch(r.video)
}

// meetingOver closes the books: how long it was, and what it costs. The caller holds roomMu.
func (e *Engine) meetingOver(r *room) {
	id, video := r.meeting, r.video
	go func() {
		defer safe.Catch()
		time.Sleep(700 * time.Millisecond) // until everybody is written off
		e.VideoClose(id)
		e.VideoTouch(video)
		if e.VideoEnded != nil {
			e.VideoEnded(id)
		}
	}()
}

// VideoClose ends a meeting in the books. Only the minutes of browsers cost here: a phone pays for its own call.
func (e *Engine) VideoClose(id int64) {
	pgx.BeginFunc(e.ctx, e.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(e.ctx, "UPDATE video_people SET state='left',left_at=now(),seconds=extract(epoch FROM now()-joined_at)::int WHERE meeting_id=$1 AND state='in'", id); err != nil {
			return err
		}
		var company int64
		var minutes, each float64
		var bills bool
		var room string
		err := tx.QueryRow(e.ctx, `UPDATE video_meetings m SET ended_at=now(),seconds=extract(epoch FROM now()-m.started_at)::int,
			minutes=coalesce((SELECT sum(ceil(p.seconds/60.0)) FROM video_people p WHERE p.meeting_id=m.id AND p.kind='web' AND p.seconds>0),0) FROM companies c,video_rooms v
			WHERE m.id=$1 AND m.ended_at IS NULL AND c.id=m.company_id AND v.id=m.room_id RETURNING m.company_id,m.minutes::float8,c.video_price::float8,c.billing_on,v.name`, id).Scan(&company, &minutes, &each, &bills, &room)
		if err != nil {
			return err
		}
		if price := math.Round(minutes*each*1e4) / 1e4; price > 0 && bills {
			if _, err = tx.Exec(e.ctx, "UPDATE video_meetings SET price=$2 WHERE id=$1", id, price); err != nil {
				return err
			}
			_, err = Post(e.ctx, tx, Entry{Company: company, Kind: "video", Amount: -price, Reference: fmt.Sprintf("video:%d", id), Note: fmt.Sprintf("%s, %.0f minutes", room, minutes)})
		}
		return err
	})
}

// recordMeeting keeps the sound of a video meeting. The caller holds roomMu.
func (e *Engine) recordMeeting(r *room) string {
	now, id, company, video := time.Now(), r.meeting, r.company, r.video
	name := fmt.Sprintf("c%d/%s/v%d-%d", company, now.UTC().Format("2006/01/02"), id, now.UnixMilli())
	ch := e.expect("rec:" + name)
	if err := e.ARI.Post(e.ctx, "/bridges/"+r.bridge+"/record", Q{"name": name, "format": "wav", "ifExists": "overwrite"}); err != nil {
		e.unexpect("rec:" + name)
		return ""
	}
	go func() {
		defer safe.Catch()
		defer e.unexpect("rec:" + name)
		select {
		case ev := <-ch:
			if ev.Type == "RecordingFinished" {
				e.DB.Sys.Exec(e.ctx, "INSERT INTO video_records(company_id,meeting_id,kind,path,seconds,started_at,done) VALUES($1,$2,'sound',$3,$4,$5,true)", company, id, name+".wav", ev.Recording.Duration, now)
				if e.VideoHeard != nil {
					e.VideoHeard(id)
				}
			}
			e.VideoTouch(video)
		case <-time.After(12 * time.Hour):
		case <-e.ctx.Done():
		}
	}()
	return urlName(name)
}

// cutVideo ends the meetings that went on when the last process stopped.
func (e *Engine) cutVideo() {
	rows, err := e.DB.Sys.Query(e.ctx, "SELECT id FROM video_meetings WHERE ended_at IS NULL")
	if err != nil {
		return
	}
	ids, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, id := range ids {
		e.VideoClose(id)
	}
	e.DB.Sys.Exec(e.ctx, "UPDATE video_people SET state='left' WHERE state IN ('in','asking','ready')")
}
