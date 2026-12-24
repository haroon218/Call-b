package voice

import (
	"encoding/binary"
	"math"
	"math/rand"
	"net"
	"slices"
	"testing"
	"time"
)

// sound makes frames of 20 ms at a loudness in dB.
func sound(ms int, db float64) [][]int16 {
	out := [][]int16{}
	for range ms / 20 {
		f := make([]int16, 320)
		for i := range f {
			f[i] = int16(rand.NormFloat64() * 32768 * math.Pow(10, db/20))
		}
		out = append(out, f)
	}
	return out
}

func hear(e *Ear, over bool, l ...[][]int16) (ev []Event) {
	for _, x := range l {
		for _, f := range x {
			if v := e.Hear(f, over); v != Nothing {
				ev = append(ev, v)
			}
		}
	}
	return
}

func TestEar(t *testing.T) {
	is := func(what string, got []Event, want ...Event) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", what, got, want)
		}
	}
	e := &Ear{Rate: 16000, Pause: 700 * time.Millisecond}
	is("silence", hear(e, false, sound(3000, -75)))
	is("a sentence with a short pause inside", hear(e, false, sound(600, -20), sound(400, -75), sound(600, -20), sound(900, -75)), Begins, Ends)
	if n := time.Duration(len(e.Take())) * time.Second / 16000; n < 1700*time.Millisecond || n > 2600*time.Millisecond {
		t.Errorf("the sentence has %v", n)
	}
	is("a click", hear(e, false, sound(60, -15), sound(900, -75)))
	is("a quiet caller", hear(e, false, sound(600, -38), sound(900, -75)), Begins, Ends)
	is("an echo while the AI talks", hear(e, true, sound(1000, -46), sound(500, -75)))
	is("a cough while the AI talks", hear(e, true, sound(160, -18), sound(900, -75)))
	is("someone who interrupts", hear(e, true, sound(700, -20), sound(900, -75)), Begins, Ends)

	e = &Ear{Rate: 16000, Pause: 700 * time.Millisecond}
	hear(e, false, sound(400, -75), sound(4000, -42)) // a loud street is taken for a voice once
	is("the same street, later", hear(e, false, sound(5000, -42)))
	is("a voice on the street", hear(e, false, sound(800, -20), sound(1200, -42)), Begins, Ends)
	is("somebody who never stops is cut", hear(e, false, slices.Repeat(slices.Concat(sound(160, -20), sound(40, -55)), 170))[:2], Begins, Ends)
}

func TestWAV(t *testing.T) {
	in := []int16{0, 1, -1, 32767, -32768}
	out, rate, err := Samples(WAV(in, 16000))
	if err != nil || rate != 16000 || !slices.Equal(in, out) || !slices.Equal(PCM(Bytes(in)), in) {
		t.Fatal(out, rate, err)
	}
	for _, bad := range [][]byte{nil, []byte("RIFF"), []byte("RIFF....WAVEdata"), WAV(in, 8000)[:40]} {
		if _, _, err := Samples(bad); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
}

func TestStream(t *testing.T) {
	s, err := Open("127.0.0.1", 16000)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	to, _ := net.ResolveUDPAddr("udp", s.Addr())
	ast, _ := net.DialUDP("udp", nil, to)
	bad, _ := net.DialUDP("udp", nil, to)
	defer ast.Close()
	defer bad.Close()
	s.Peer(ast.LocalAddr().(*net.UDPAddr))
	pkt := func(v int16) []byte {
		b := make([]byte, 12+640)
		b[0], b[1] = 0x80, 118
		for i := range 320 {
			binary.BigEndian.PutUint16(b[12+2*i:], uint16(v))
		}
		return b
	}
	bad.Write(pkt(99))
	ast.Write(pkt(-7))
	heard := []int16{}
	for range 10 {
		f := <-s.In
		if len(f) != 320 {
			t.Fatal(len(f))
		}
		if f[0] != 0 {
			heard = append(heard, f[0])
		}
	}
	if !slices.Equal(heard, []int16{-7}) {
		t.Errorf("heard %v", heard)
	}

	tone := func(n int, v int16) []int16 { return slices.Repeat([]int16{v}, n) }
	s.Play(1, tone(1600, 5)) // 100 ms
	s.Play(2, tone(16000, 6))
	time.Sleep(400 * time.Millisecond)
	s.Pause()
	time.Sleep(100 * time.Millisecond)
	tag, part := s.Clear()
	if h := s.Heard(); !slices.Equal(h, []int{1}) || tag != 2 || part < .2 || part > .4 {
		t.Errorf("heard %v, cut %d at %.2f", h, tag, part)
	}
	if s.Busy() || s.Paused() {
		t.Error("still busy")
	}
	s.Play(3, tone(800, 7))
	select {
	case <-s.Quiet:
	case <-time.After(time.Second):
		t.Error("never quiet")
	}
	ast.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	b, n, marks, sum := make([]byte, 2000), 0, 0, 0
	for {
		k, err := ast.Read(b)
		if err != nil {
			break
		}
		if k != 652 {
			t.Fatal(k)
		}
		if b[1]&0x80 != 0 {
			marks++
		}
		n++
		sum += int(int16(binary.BigEndian.Uint16(b[12:])))
	}
	if n < 18 || n > 28 || marks != 2 {
		t.Errorf("%d packets, %d starts", n, marks)
	}
}

func TestRates(t *testing.T) {
	tone := func(hz float64, rate, n int) []int16 {
		b := make([]int16, n)
		for i := range b {
			b[i] = int16(8000 * math.Sin(2*math.Pi*hz*float64(i)/float64(rate)))
		}
		return b
	}
	off := func(a, b []int16) (d float64) {
		for i := 100; i < min(len(a), len(b))-100; i++ {
			d = max(d, math.Abs(float64(a[i])-float64(b[i])))
		}
		return
	}
	if d := off(Half(tone(1000, 16000, 3200)), tone(1000, 8000, 1600)); d > 300 {
		t.Error("half is wrong by", d)
	}
	if d := off(Double(tone(1000, 8000, 1600)), tone(1000, 16000, 3200)); d > 300 {
		t.Error("double is wrong by", d)
	}
	if d := off(Half(tone(6500, 16000, 3200)), make([]int16, 1600)); d > 400 {
		t.Error("high tones come back as noise", d)
	}
}
