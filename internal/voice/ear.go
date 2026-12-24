// Package voice carries the sound of a phone call between Asterisk and an AI: it hears when somebody speaks, and plays what is said.
package voice

import (
	"encoding/binary"
	"errors"
	"math"
	"slices"
	"time"
)

const Tick = 20 * time.Millisecond

// Ear finds the sentences in the sound of a caller by its loudness, compared with the noise of the line.
type Ear struct {
	Rate  int
	Pause time.Duration // this much silence ends a sentence
	noise float64       // the quietest moment of the last two seconds: speech always has gaps, the noise of a street has none
	past  []float64
	last  []bool    // was it voice, newest last
	pre   [][]int16 // the start of a word is quiet, so a little is kept from before
	buf   []int16
	on    bool
	quiet int // frames of silence since the last voice
}

type Event int

const (
	Nothing Event = iota
	Begins        // somebody starts to speak
	Ends          // and stops; Take gives the sound
)

const longest = 30 * time.Second

func level(f []int16) float64 {
	if len(f) == 0 {
		return -90
	}
	mean, sum := 0.0, 0.0
	for _, v := range f {
		mean += float64(v)
	}
	mean /= float64(len(f)) // some lines have a constant offset
	for _, v := range f {
		d := float64(v) - mean
		sum += d * d
	}
	return max(-90, 10*math.Log10(sum/float64(len(f))/(32768*32768)+1e-9))
}

// Hear takes 20 ms of sound. While the other side talks (over), only clear and longer speech counts, so an echo or a cough does not stop it.
func (e *Ear) Hear(f []int16, over bool) Event {
	l := level(f)
	if e.past = append(e.past, l); len(e.past) > 100 {
		e.past = e.past[1:]
	}
	e.noise = -60
	if len(e.past) == 100 {
		e.noise = max(-60, slices.Min(e.past))
	}
	limit, need, of := min(max(e.noise+10, -48), -24), 5, 9
	if e.on {
		limit -= 3
	} else if over {
		limit, need, of = limit+5, 13, 18
	}
	voiced := l > limit
	e.last = append(e.last, voiced)
	if len(e.last) > 18 {
		e.last = e.last[1:]
	}
	if !e.on {
		e.pre = append(e.pre, f)
		if len(e.pre) > 24 {
			e.pre = e.pre[1:]
		}
		n := 0
		for _, v := range e.last[max(0, len(e.last)-of):] {
			if v {
				n++
			}
		}
		if n < need {
			return Nothing
		}
		e.on, e.quiet, e.buf = true, 0, nil
		for _, p := range e.pre {
			e.buf = append(e.buf, p...)
		}
		e.pre = nil
		return Begins
	}
	e.buf = append(e.buf, f...)
	if voiced {
		e.quiet = 0
	} else {
		e.quiet++
	}
	if time.Duration(e.quiet)*Tick >= e.Pause || len(e.buf) > int(longest.Seconds())*e.Rate {
		e.on, e.last = false, nil
		return Ends
	}
	return Nothing
}

func (e *Ear) Speaking() bool { return e.on }

// Len says how much sound of this sentence was kept so far.
func (e *Ear) Len() int { return len(e.buf) }

// Take gives the sentence that just ended, without most of the silence behind it.
func (e *Ear) Take() []int16 {
	b := e.buf
	if cut := e.quiet*e.Rate/50 - e.Rate/5; cut > 0 && cut < len(b) {
		b = b[:len(b)-cut]
	}
	e.buf = nil
	return b
}

// Drop forgets what was heard.
func (e *Ear) Drop() { e.on, e.last, e.buf, e.pre, e.quiet = false, nil, nil, nil, 0 }

// WAV packs 16 bit samples of one channel.
func WAV(pcm []int16, rate int) []byte {
	b := make([]byte, 44+2*len(pcm))
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(36+2*len(pcm)))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], uint32(rate))
	binary.LittleEndian.PutUint32(b[28:], uint32(2*rate))
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(2*len(pcm)))
	for i, v := range pcm {
		binary.LittleEndian.PutUint16(b[44+2*i:], uint16(v))
	}
	return b
}

// Samples reads a WAV of 16 bit and one channel.
func Samples(b []byte) (pcm []int16, rate int, err error) {
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, 0, errors.New("this is not a WAV file")
	}
	for at := 12; at+8 <= len(b); {
		id, n := string(b[at:at+4]), int(binary.LittleEndian.Uint32(b[at+4:]))
		at += 8
		if n < 0 || n > len(b)-at { // a stream does not know its length yet
			n = len(b) - at
		}
		switch id {
		case "fmt ":
			if n < 16 || binary.LittleEndian.Uint16(b[at:]) != 1 || binary.LittleEndian.Uint16(b[at+2:]) != 1 || binary.LittleEndian.Uint16(b[at+14:]) != 16 {
				return nil, 0, errors.New("only 16 bit sound with one channel can be read")
			}
			rate = int(binary.LittleEndian.Uint32(b[at+4:]))
		case "data":
			return PCM(b[at : at+n]), rate, nil
		}
		at += n + n&1
	}
	return nil, 0, errors.New("there is no sound in this file")
}

// PCM reads little-endian samples.
func PCM(b []byte) []int16 {
	out := make([]int16, len(b)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return out
}

// Bytes writes little-endian samples.
func Bytes(pcm []int16) []byte {
	b := make([]byte, 2*len(pcm))
	for i, v := range pcm {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(v))
	}
	return b
}
