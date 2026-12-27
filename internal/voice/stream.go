package voice

import (
	"encoding/binary"
	"github.com/haroon218/call-b/internal/safe"
	"math/rand/v2"
	"net"
	"sync"
	"time"
)

// Stream is the sound of one call in both directions, as RTP packets with 16 bit samples.
type Stream struct {
	Rate  int
	In    chan []int16  // what the caller says, 20 ms each, also when nobody speaks
	Quiet chan struct{} // everything was played

	conn   *net.UDPConn
	got    chan []int16
	mu     sync.Mutex
	peer   *net.UDPAddr
	typ    byte
	queue  []*piece
	paused bool
	done   []int // pieces that were heard to the end
	once   sync.Once
	stop   chan struct{}
}

type piece struct {
	tag, at int
	pcm     []int16
}

// Open waits for sound on a free port of this address.
func Open(host string, rate int) (*Stream, error) {
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(host)})
	if err != nil {
		return nil, err
	}
	c.SetReadBuffer(1 << 19)
	s := &Stream{Rate: rate, In: make(chan []int16, 50), Quiet: make(chan struct{}, 1), conn: c, got: make(chan []int16, 100), typ: 11, stop: make(chan struct{})}
	go func() { defer safe.Catch(); s.read() }()
	go func() { defer safe.Catch(); s.run() }()
	return s, nil
}

func (s *Stream) Addr() string { return s.conn.LocalAddr().String() }

// Peer says where Asterisk listens. Packets from elsewhere are ignored.
func (s *Stream) Peer(a *net.UDPAddr) { s.mu.Lock(); s.peer = a; s.mu.Unlock() }

func (s *Stream) Close() { s.once.Do(func() { close(s.stop); s.conn.Close() }) }

func (s *Stream) read() {
	b := make([]byte, 4096)
	for {
		n, from, err := s.conn.ReadFromUDP(b)
		if err != nil {
			return
		}
		s.mu.Lock()
		ok := s.peer != nil && s.peer.Port == from.Port && s.peer.IP.Equal(from.IP)
		if ok && n > 1 {
			s.typ = b[1] & 0x7f
		}
		s.mu.Unlock()
		if !ok || n < 12 || b[0]>>6 != 2 {
			continue
		}
		at := 12 + 4*int(b[0]&0x0f)
		if b[0]&0x10 != 0 && at+4 <= n {
			at += 4 + 4*int(binary.BigEndian.Uint16(b[at+2:]))
		}
		if b[0]&0x20 != 0 {
			n -= int(b[n-1])
		}
		if at >= n {
			continue
		}
		f := make([]int16, (n-at)/2)
		for i := range f {
			f[i] = int16(binary.BigEndian.Uint16(b[at+2*i:]))
		}
		select {
		case s.got <- f:
		default: // nobody listens
		}
	}
}

// run is the clock of the call: every 20 ms one packet out, and one piece of sound in.
func (s *Stream) run() {
	size := s.Rate / 50
	seq, ts, id := uint16(rand.Uint32()), rand.Uint32(), rand.Uint32()
	next := time.Now()
	var in []int16
	talking := false
	pkt := make([]byte, 12+2*size)
	for {
		next = next.Add(Tick)
		if d := time.Until(next); d > 0 {
			select {
			case <-s.stop:
				return
			case <-time.After(d):
			}
		} else if d < -time.Second { // the machine stood still
			next = time.Now()
		}
		for more := true; more; {
			select {
			case f := <-s.got:
				in = append(in, f...)
			default:
				more = false
			}
		}
		if len(in) > 15*size { // more than 300 ms behind
			in = in[len(in)-5*size:]
		}
		f := make([]int16, size)
		if len(in) >= size {
			copy(f, in)
			in = in[size:]
		}
		select {
		case s.In <- f:
		default:
		}

		s.mu.Lock()
		out := []int16(nil)
		if len(s.queue) > 0 && !s.paused {
			out = make([]int16, size)
			for at := 0; at < size && len(s.queue) > 0; {
				p := s.queue[0]
				n := copy(out[at:], p.pcm[p.at:])
				at, p.at = at+n, p.at+n
				if p.at >= len(p.pcm) {
					s.done, s.queue = append(s.done, p.tag), s.queue[1:]
				}
			}
			if len(s.queue) == 0 {
				select {
				case s.Quiet <- struct{}{}:
				default:
				}
			}
		}
		peer, typ := s.peer, s.typ
		s.mu.Unlock()
		ts += uint32(size)
		if out == nil || peer == nil {
			talking = false
			continue
		}
		pkt[0], pkt[1] = 0x80, typ
		if !talking {
			pkt[1] |= 0x80
			talking = true
		}
		binary.BigEndian.PutUint16(pkt[2:], seq)
		binary.BigEndian.PutUint32(pkt[4:], ts)
		binary.BigEndian.PutUint32(pkt[8:], id)
		for i, v := range out {
			binary.BigEndian.PutUint16(pkt[12+2*i:], uint16(v))
		}
		seq++
		s.conn.WriteToUDP(pkt, peer)
	}
}

// Play adds sound to what is said. The tag tells later what was heard.
func (s *Stream) Play(tag int, pcm []int16) {
	if len(pcm) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.Quiet: // it goes on
	default:
	}
	s.queue = append(s.queue, &piece{tag: tag, pcm: pcm})
}

func (s *Stream) Busy() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.queue) > 0 }

// Pause stops in the middle of a word, Resume goes on there.
func (s *Stream) Pause()       { s.mu.Lock(); s.paused = true; s.mu.Unlock() }
func (s *Stream) Resume()      { s.mu.Lock(); s.paused = false; s.mu.Unlock() }
func (s *Stream) Paused() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.paused }

// Heard gives the pieces that were played to the end since the last time it was asked.
func (s *Stream) Heard() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.done
	s.done = nil
	return d
}

// Clear drops everything that was not said yet. It tells which piece was cut, and how much of it was heard.
func (s *Stream) Clear() (tag int, part float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tag = -1
	if len(s.queue) > 0 {
		p := s.queue[0]
		tag, part = p.tag, float64(p.at)/float64(len(p.pcm))
	}
	s.queue, s.paused = nil, false
	return
}
