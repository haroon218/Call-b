package voice

import "math"

// lowpass keeps what fits into half of the rate: a sinc under a Hamming window.
var lowpass = func() (h [33]float64) {
	sum := 0.0
	for i := range h {
		x := float64(i - 16)
		h[i] = 0.54 + 0.46*math.Cos(math.Pi*x/16)
		if x != 0 {
			h[i] *= math.Sin(math.Pi*x*0.46) / (math.Pi * x * 0.46)
		}
		sum += h[i]
	}
	for i := range h {
		h[i] /= sum
	}
	return
}()

func clip(v float64) int16 { return int16(max(-32768, min(32767, math.Round(v)))) }

// Half changes 16 kHz into 8 kHz.
func Half(in []int16) []int16 {
	out := make([]int16, len(in)/2)
	for i := range out {
		v := 0.0
		for k, h := range lowpass {
			if at := 2*i + k - 16; at >= 0 && at < len(in) {
				v += h * float64(in[at])
			}
		}
		out[i] = clip(v)
	}
	return out
}

// Double changes 8 kHz into 16 kHz.
func Double(in []int16) []int16 {
	out := make([]int16, 2*len(in))
	for i := range out {
		v := 0.0
		for k, h := range lowpass {
			if at := i + k - 16; at >= 0 && at&1 == 0 && at < len(out) {
				v += 2 * h * float64(in[at/2])
			}
		}
		out[i] = clip(v)
	}
	return out
}
