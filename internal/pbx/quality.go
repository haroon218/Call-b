package pbx

import (
	"math"
	"time"
)

// quality is what one side of a call hears and sends, taken from the sound stream itself.
type quality struct {
	MOS    float64
	Loss   float64 // percent, the worse direction
	Jitter int     // ms
	RTT    int     // ms
	Silent bool    // no sound has arrived from this side
	at     time.Time
	call   int64
	co     int64
	user   int64
}

type rtpStats struct {
	TxCount  float64 `json:"txcount"`
	RxCount  float64 `json:"rxcount"`
	RxLost   float64 `json:"rxploss"`
	TxLost   float64 `json:"txploss"`
	RxJitter float64 `json:"rxjitter"`
	TxJitter float64 `json:"txjitter"`
	RTT      float64 `json:"rtt"`
}

// mos estimates how people would rate the sound (E-model, simplified): delay and jitter hurt a little, lost packets a lot.
func mos(lossPct, jitterMs, rttMs float64) float64 {
	d := rttMs/2 + 2*jitterMs + 10
	r := 93.2 - d/40
	if d >= 160 {
		r = 93.2 - (d-120)/10
	}
	r = max(0, r-2.5*lossPct)
	return math.Round(100*max(1, 1+0.035*r+0.000007*r*(r-60)*(100-r))) / 100
}

func (s rtpStats) quality(up time.Duration) quality {
	share := func(lost, got float64) float64 {
		if lost <= 0 || lost+got <= 0 {
			return 0
		}
		return min(100, 100*lost/(lost+got))
	}
	q := quality{Loss: max(share(s.RxLost, s.RxCount), share(s.TxLost, s.TxCount)), Jitter: int(1000 * max(s.RxJitter, s.TxJitter)), RTT: int(1000 * s.RTT)}
	q.Silent = s.RxCount == 0 && up > 6*time.Second
	q.MOS = mos(q.Loss, float64(q.Jitter), float64(q.RTT))
	if q.Silent {
		q.MOS = 1
	}
	return q
}

// qualityLoop looks at the sound of every live call, soon after it starts and then every ten seconds.
func (e *Engine) qualityLoop() {
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
		if !e.Online() {
			continue
		}
		type job struct {
			l    *Leg
			q    quality
			call *Call
		}
		jobs := []job{}
		e.mu.Lock()
		cs := make([]*Call, 0, len(e.calls))
		for _, c := range e.calls {
			cs = append(cs, c)
		}
		e.mu.Unlock()
		for _, c := range cs {
			c.mu.Lock()
			for _, l := range []*Leg{c.cust, c.agent} {
				if l == nil || !l.answered.Load() || !l.Alive() || time.Since(l.upAt()) < 3*time.Second {
					continue
				}
				if old := l.sound.Load(); old != nil && time.Since(old.at) < 10*time.Second {
					continue
				}
				j := job{l: l, call: c, q: quality{call: c.ID, co: c.Company}}
				if l == c.agent {
					j.q.user = c.user
				} else if c.Dir == "internal" {
					j.q.user = c.peerUser
				}
				jobs = append(jobs, j)
			}
			c.mu.Unlock()
		}
		for _, j := range jobs {
			var s rtpStats
			if e.ARI.Do(e.ctx, "GET", "/channels/"+j.l.ID+"/rtp_statistics", nil, nil, &s) != nil {
				continue
			}
			q := s.quality(time.Since(j.l.upAt()))
			q.call, q.co, q.user, q.at = j.q.call, j.q.co, j.q.user, time.Now()
			j.l.sound.Store(&q)
		}
	}
}

func (l *Leg) upAt() time.Time { return time.Unix(0, l.upNano.Load()) }

// keepQuality stores the last measurement when a side leaves the call.
func (e *Engine) keepQuality(l *Leg) {
	q := l.sound.Load()
	if q == nil {
		return
	}
	side := "outside"
	if q.user != 0 {
		side = "agent"
	}
	e.DB.Sys.Exec(e.ctx, "INSERT INTO call_quality(company_id,call_id,side,user_id,trunk_id,mos,loss,jitter_ms,rtt_ms,silent) SELECT $1,$2,$3,nullif($4::bigint,0),(SELECT trunk_id FROM calls WHERE id=$2 AND $3='outside'),$5,$6,$7,$8,$9",
		q.co, q.call, side, q.user, q.MOS, q.Loss, q.Jitter, q.RTT, q.Silent)
}
