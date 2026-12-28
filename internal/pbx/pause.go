package pbx

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/haroon218/call-b/internal/safe"
)

// A recording goes silent while a customer says card details. It keeps its length, so everything after it stays where it belongs.

// RecordRules are what a company decided about recordings.
type RecordRules struct {
	Pause  bool     `json:"pause"`       // agents may pause
	Stop   bool     `json:"stop"`        // agents may stop for good
	Max    int      `json:"max_seconds"` // then it goes on by itself
	Quiet  bool     `json:"quiet"`       // people who listen in hear nothing meanwhile
	Fields bool     `json:"card_fields"` // the dialer in other websites pauses when a card field is used
	Pages  []string `json:"pages"`       // and on these pages
}

func (e *Engine) RecordRules(ctx context.Context, company int64) RecordRules {
	r := RecordRules{Pause: true, Stop: true, Max: 120, Quiet: true, Fields: true, Pages: []string{}}
	e.DB.Sys.QueryRow(ctx, "SELECT pause,stop,max_seconds,quiet,card_fields,pages FROM recording_rules WHERE company_id=$1", company).Scan(&r.Pause, &r.Stop, &r.Max, &r.Quiet, &r.Fields, &r.Pages)
	return r
}

// silencer mutes the files that are being written now.
type silencer struct {
	mu    sync.Mutex
	on    bool
	names []string
}

func (s *silencer) add(e *Engine, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.names = append(s.names, name)
	if s.on {
		e.mute(name, true)
	}
}

func (s *silencer) set(e *Engine, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.on == on {
		return nil
	}
	var err error
	for _, n := range s.names {
		err = errors.Join(err, e.mute(n, on))
	}
	if err == nil || !on {
		s.on = on
		return nil
	}
	for _, n := range s.names { // all or nothing
		e.mute(n, false)
	}
	slog.Error("recording could not be paused", "err", err)
	return errors.New("the recording could not be paused. Do not let the customer say the card number")
}

func (e *Engine) mute(name string, on bool) error {
	if on {
		return e.ARI.Post(e.ctx, "/recordings/live/"+urlName(name)+"/mute", nil)
	}
	return e.ARI.Delete(e.ctx, "/recordings/live/"+urlName(name)+"/mute", nil)
}

// pauser is the pause of one call. Only the goroutine that runs the conversation uses it.
type pauser struct {
	e   *Engine
	c   *Call
	id  int64
	end <-chan time.Time
	s   *silencer
}

// begin pauses, or makes a pause longer.
func (p *pauser) begin(s *silencer, m cmd) error {
	e, c := p.e, p.c
	r := e.RecordRules(e.ctx, c.Company)
	if !r.Pause && !m.boss {
		return errors.New("your company does not allow pauses")
	}
	if s == nil {
		return errors.New("this call is not being recorded")
	}
	long := time.Duration(r.Max) * time.Second
	if p.end == nil {
		if err := s.set(e, true); err != nil {
			return err
		}
		how := m.dest.How
		if how != "keys" && how != "page" && how != "api" {
			how = "button"
		}
		now := time.Now()
		e.DB.Sys.QueryRow(e.ctx, "INSERT INTO recording_pauses(company_id,call_id,user_id,how,started_at) VALUES($1,$2,nullif($3,0),$4,$5) RETURNING id", c.Company, c.ID, m.user, how, now).Scan(&p.id)
		p.s = s
		c.mu.Lock()
		c.paused = now
		c.mu.Unlock()
		if r.Quiet {
			e.hush(c, true)
		}
		c.log(e, "recording_paused", map[string]any{"by": m.user, "how": how})
	}
	p.end = time.After(long)
	c.mu.Lock()
	c.pauseEnds = time.Now().Add(long)
	c.mu.Unlock()
	return nil
}

// over lets the recording go on.
func (p *pauser) over(by string) error {
	if p.end == nil {
		return errors.New("the recording is not paused")
	}
	e, c := p.e, p.c
	p.end = nil
	c.mu.Lock()
	c.paused = time.Time{}
	c.mu.Unlock()
	e.DB.Sys.Exec(e.ctx, "UPDATE recording_pauses SET ended_at=$2,ended_by=$3 WHERE id=$1", p.id, time.Now(), by)
	if by != "call" && by != "stop" {
		p.s.set(e, false)
	}
	e.hush(c, false)
	c.log(e, "recording_resumed", map[string]any{"by": by})
	return nil
}

// resumed says who ended the pause.
func resumed(m cmd) string {
	switch m.dest.How {
	case "page", "api":
		return m.dest.How
	}
	return "person"
}

// hush keeps those who listen in out of the conversation. Whoever takes part in it stays.
func (e *Engine) hush(c *Call, on bool) {
	c.mu.Lock()
	if c.hushed == on {
		c.mu.Unlock()
		return
	}
	c.hushed = on
	type pair struct {
		bridge, snoop string
		user          int64
		mode          string
	}
	var l []pair
	for _, m := range c.monitors {
		if m.snoop != nil && m.bridge != "" {
			l = append(l, pair{m.bridge, m.snoop.ID, m.user, m.mode})
		}
	}
	c.mu.Unlock()
	for _, x := range l {
		e.ARI.Post(e.ctx, "/bridges/"+x.bridge+map[bool]string{true: "/removeChannel", false: "/addChannel"}[on], Q{"channel": x.snoop})
		e.Hub.ToUser(x.user, "monitor", map[string]any{"call_id": c.ID, "mode": x.mode, "hushed": on})
	}
}

// gapsOf is SQL for the silent parts of a recording that began at $2 and is $3 seconds long, of the call $1.
const gapsOf = `(SELECT coalesce(jsonb_agg(jsonb_build_array(round(greatest(0,extract(epoch FROM p.started_at-$2::timestamptz)),1),round(least($3::int,extract(epoch FROM coalesce(p.ended_at,now())-$2::timestamptz)),1),'pause') ORDER BY p.started_at),'[]')
	FROM recording_pauses p WHERE p.call_id=$1 AND p.started_at<$2::timestamptz+make_interval(secs=>$3::int) AND coalesce(p.ended_at,now())>$2::timestamptz)`

// noteSecure writes down whether the line and the sound to the outside are encrypted.
func (e *Engine) noteSecure(c *Call, l *Leg) {
	defer safe.Catch()
	if l == nil {
		return
	}
	var tls bool
	if e.DB.Sys.QueryRow(e.ctx, "SELECT t.transport LIKE 'transport-tls%' FROM calls c JOIN trunks t ON t.id=c.trunk_id WHERE c.id=$1", c.ID).Scan(&tls); !tls {
		return
	}
	yes := func(k string) bool {
		var v struct{ Value string }
		e.ARI.Do(e.ctx, "GET", "/channels/"+l.ID+"/variable", Q{"variable": k}, nil, &v)
		return strings.TrimSpace(v.Value) == "1"
	}
	if !yes("CHANNEL(pjsip,secure)") {
		return
	}
	how := "line"
	for range 5 { // the keys of the sound are agreed on a moment later
		if yes("CHANNEL(rtp,secure,audio)") {
			how = "both"
			break
		}
		select {
		case <-time.After(300 * time.Millisecond):
		case <-l.Done():
		}
	}
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET secure=$2 WHERE id=$1", c.ID, how)
}
