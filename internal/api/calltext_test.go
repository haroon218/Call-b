package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haroon218/call-b/internal/voice"
)

// talk makes 8 kHz sound with a voice in the given stretches of seconds.
func talk(secs float64, loud float64, on ...[2]float64) []int16 {
	r := rand.New(rand.NewPCG(1, 2))
	out := make([]int16, int(secs*phoneRate))
	for i := range out {
		t := float64(i) / phoneRate
		v := (r.Float64() - 0.5) * 60
		for _, s := range on {
			if t >= s[0] && t < s[1] {
				v += loud * (math.Sin(2*math.Pi*180*t) + 0.6*math.Sin(2*math.Pi*720*t)) * (0.7 + 0.3*math.Sin(2*math.Pi*4*t))
			}
		}
		out[i] = int16(v)
	}
	return out
}

func raw(p []int16) *bytes.Reader {
	b := make([]byte, 0, len(p)*2)
	for _, v := range p {
		b = binary.LittleEndian.AppendUint16(b, uint16(v))
	}
	return bytes.NewReader(b)
}

func near(t *testing.T, what string, got, want, by int) {
	t.Helper()
	if got < want-by || got > want+by {
		t.Errorf("%s: got %d, want about %d", what, got, want)
	}
}

func TestSpeechIsCutWhereItIs(t *testing.T) {
	in, ms := speechIn(raw(talk(20, 6000, [2]float64{1, 3}, [2]float64{8, 9.5}, [2]float64{10, 11})), "customer", "a", 0)
	out, _ := speechIn(raw(talk(20, 6000, [2]float64{4, 7}, [2]float64{14, 18})), "agent", "b", 40)
	near(t, "length", ms, 20000, 40)
	if len(in) != 3 && len(in) != 2 || len(out) != 2 {
		t.Fatalf("pieces: %d and %d", len(in), len(out))
	}
	near(t, "first begins", in[0].from, 1000, 350)
	near(t, "first ends", in[0].to, 3000, 350)
	near(t, "agent begins", out[0].from, 4040, 350)
	near(t, "place in the file, with a short lead-in", out[0].at, 3640, 200)
	l := turns(in, out)
	who := ""
	for _, x := range l {
		who += x.who[:1]
	}
	if who != "caca" { // the two sentences at 8 and 10 belong together
		t.Errorf("order: %s", who)
	}
	x := sums(l, ms, nil)
	near(t, "customer, with the short pause inside", x.customer, 5000, 500)
	near(t, "agent", x.agent, 7000, 500)
	near(t, "longest silence", x.longest, 3000, 500)
	if y := sums(l, ms, [][2]int{{11500, 13500}}); y.longest >= x.longest {
		t.Errorf("a hold counts as silence: %d", y.longest)
	}
}

func TestEchoIsNotSpeech(t *testing.T) {
	in, _ := speechIn(raw(talk(10, 400, [2]float64{4.1, 7.1})), "customer", "a", 0)
	out, _ := speechIn(raw(talk(10, 9000, [2]float64{4, 7})), "agent", "b", 0)
	if len(out) != 1 {
		t.Fatalf("%d pieces", len(out))
	}
	for _, x := range turns(in, out) {
		if x.who == "customer" {
			t.Error("the echo was kept")
		}
	}
}

func TestInterruptions(t *testing.T) {
	l := []utter{{who: "customer", from: 0, to: 5000}, {who: "agent", from: 3000, to: 8000}, {who: "customer", from: 8200, to: 9000}, {who: "agent", from: 8900, to: 9900}}
	if x := sums(l, 10000, nil); x.cuts != 1 {
		t.Errorf("%d interruptions", x.cuts)
	}
}

func TestCardNumbersAreHidden(t *testing.T) {
	c := func(s ...string) (l []utter) {
		for i, x := range s {
			l = append(l, utter{who: []string{"customer", "agent"}[i%2], text: x})
		}
		return
	}
	for _, x := range []struct {
		in    []utter
		clean bool
	}{
		{c("My card is 4111 1111 1111 1111, please."), true},
		{c("4111-1111", "Yes?", "1111", "Go on", "1111, and then"), true},
		{c("Order 1042 from the 3rd, and my phone is 0300 5551000."), false},
		{c("My number is 0300 5551000", "Thank you", "and the order is 1042"), false},
	} {
		was := x.in[0].text
		hideNumbers(x.in)
		if hidden := strings.Contains(x.in[0].text, hiddenNumber); hidden != x.clean {
			t.Errorf("%q became %q", was, x.in[0].text)
		}
		if x.clean {
			for _, y := range x.in {
				if strings.Contains(y.text, "1111") {
					t.Errorf("a part stayed: %q", y.text)
				}
			}
		}
	}
}

func TestScore(t *testing.T) {
	p := func(v float64) *float64 { return &v }
	l := []criterion{{Label: "a", Max: 10}, {Label: "b", Max: 30, Fatal: true}, {Label: "c", Max: 60}}
	for _, x := range []struct {
		p         map[string]*float64
		score     float64
		fatal, ok bool
	}{
		{map[string]*float64{"0": p(5), "1": p(30), "2": p(60)}, 95, false, true},
		{map[string]*float64{"0": p(10), "1": p(30), "2": nil}, 100, false, true}, // c does not fit this call
		{map[string]*float64{"0": p(10), "1": p(0), "2": p(60)}, 0, true, true},
		{map[string]*float64{"0": p(99), "1": p(15), "2": p(-4)}, 25, false, true},
		{map[string]*float64{"0": p(10), "1": nil, "2": nil}, 100, false, true},
		{map[string]*float64{"0": nil, "1": nil, "2": nil}, 0, false, false},
	} {
		if s, f, ok := scoreOf(l, x.p); s != x.score || f != x.fatal || ok != x.ok {
			t.Errorf("%v: %v %v %v", x.p, s, f, ok)
		}
	}
}

func TestPiecesOfAFile(t *testing.T) {
	name := filepath.Join(t.TempDir(), "a.wav")
	os.WriteFile(name, voice.WAV(talk(6, 6000, [2]float64{2, 4}), phoneRate), 0o600)
	f, at, done, err := phoneWAV(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	f.Seek(at, 0)
	l, _ := speechIn(f, "customer", name, 0)
	done()
	if len(l) != 1 {
		t.Fatalf("%d pieces", len(l))
	}
	w, err := readPiece(name, &l[0])
	if err != nil {
		t.Fatal(err)
	}
	if rate := binary.LittleEndian.Uint32(w[24:]); rate != 16000 {
		t.Errorf("%d Hz", rate)
	}
	near(t, "length", (len(w)-44)/32, l[0].clip, 5)
	if loudness(samples(w[44:])) < -40 {
		t.Error("the piece is silent")
	}
}
