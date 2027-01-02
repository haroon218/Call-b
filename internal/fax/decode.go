package fax

import (
	"encoding/binary"
	"image"
	"image/color"
	"math/bits"
)

// Machines send lines in one dimension or in two (T.4). Asterisk keeps what came over the line in the second form, which the usual picture libraries do not read.

type runs map[uint32]int // code word with a one in front of it

var whites, blacks = words(whiteShort[:], whiteLong[:]), words(blackShort[:], blackLong[:])

func words(short, long []code) runs {
	m := runs{}
	for i, c := range short {
		m[1<<c.n|c.bits] = i
	}
	for i, c := range long {
		m[1<<c.n|c.bits] = 64 * (i + 1)
	}
	return m
}

type bitReader struct {
	b   []byte
	pos int // in bits
	low bool
}

func (r *bitReader) peek() (v uint32, ok bool) {
	if r.pos>>3 >= len(r.b) {
		return 0, false
	}
	c := r.b[r.pos>>3]
	if r.low {
		return uint32(c>>(r.pos&7)) & 1, true
	}
	return uint32(c>>(7-r.pos&7)) & 1, true
}

func (r *bitReader) bit() (uint32, bool) {
	v, ok := r.peek()
	r.pos++
	return v, ok
}

// length reads one run. It may be made of several words.
func (r *bitReader) length(black bool) (int, bool) {
	m, sum := whites, 0
	if black {
		m = blacks
	}
	for {
		w := uint32(1)
		for {
			v, ok := r.bit()
			if !ok || bits.Len32(w) > 13 {
				return 0, false
			}
			w = w<<1 | v
			if n, ok := m[w]; ok {
				sum += n
				if n < 64 {
					return sum, true
				}
				break
			}
		}
	}
}

// line looks for the sign that a new line starts. near says that only zeros may stand before it.
func (r *bitReader) line(near bool) bool {
	zeros := 0
	for {
		v, ok := r.bit()
		if !ok {
			return false
		}
		if v == 0 {
			zeros++
			continue
		}
		if zeros >= 11 {
			return true
		}
		if near {
			return false
		}
		zeros = 0
	}
}

// unpack reads a page of group 3. A damaged line looks like the one above it, as on a fax machine.
func unpack(b []byte, low, two bool, w, h int) *Page {
	p, r := blank(w, h), &bitReader{b: b, low: low}
	above := []int{w}
	y, ends := 0, 0
	signs := true
	for y < h {
		at := r.pos
		if !r.line(true) {
			if signs = y > 0 && signs; signs { // something is broken: go on at the next line
				r.pos = at
				if !r.line(false) {
					break
				}
			} else {
				r.pos = at // a file without signs between the lines
			}
		}
		flat := true
		if two && signs {
			v, ok := r.bit()
			if !ok {
				break
			}
			flat = v == 1
		}
		at = r.pos
		if signs && r.line(true) && r.pos-at == 12 { // two signs in a row: the page is over
			if ends++; ends >= 1 {
				break
			}
		}
		r.pos = at
		var now []int
		var ok bool
		if flat {
			now, ok = r.flat(w)
		} else {
			now, ok = r.against(above, w)
		}
		if !ok {
			if !signs {
				break
			}
			now = above
		}
		for i := 0; i+1 < len(now); i += 2 {
			for x := now[i]; x < now[i+1]; x++ {
				p.set(x, y)
			}
		}
		above = now
		y++
	}
	return p
}

// flat reads a line on its own. The result is where the colour changes, beginning with the first black dot.
func (r *bitReader) flat(w int) ([]int, bool) {
	var out []int
	for x, black := 0, false; x < w; black = !black {
		n, ok := r.length(black)
		if !ok || x+n > w {
			return nil, false
		}
		x += n
		out = append(out, x)
	}
	return closed(out, w), true
}

// closed makes sure that black runs have an end.
func closed(l []int, w int) []int {
	if len(l)%2 == 1 {
		l = append(l, w)
	}
	return l
}

// against reads a line that says how it differs from the one above.
func (r *bitReader) against(above []int, w int) ([]int, bool) {
	var out []int
	for a, black := -1, false; a < w; {
		i := 0
		if black {
			i = 1
		}
		for i < len(above) && above[i] <= a {
			i += 2
		}
		b1, b2 := w, w
		if i < len(above) {
			b1 = above[i]
		}
		if i+1 < len(above) {
			b2 = above[i+1]
		}
		shift, zeros := 0, 0
		for {
			v, ok := r.bit()
			if !ok || zeros > 6 {
				return nil, false
			}
			if v == 1 {
				break
			}
			zeros++
		}
		switch zeros {
		case 0: // straight down
		case 1, 4, 5: // one, two or three dots beside it
			v, _ := r.bit()
			if shift = max(1, zeros-2); v == 0 {
				shift = -shift
			}
		case 2: // two runs of their own
			n, ok := r.length(black)
			m, ok2 := r.length(!black)
			from := max(a, 0)
			if !ok || !ok2 || from+n+m > w {
				return nil, false
			}
			out = append(out, from+n, from+n+m)
			a = from + n + m
			continue
		case 3: // the run above ends, ours goes on
			a = b2
			continue
		default:
			return nil, false
		}
		x := b1 + shift
		if x < max(a, 0) || x > w {
			return nil, false
		}
		out = append(out, x)
		a, black = x, !black
	}
	return closed(out, w), true
}

// group3 reads the page at this address when it is packed in that way.
func group3(b []byte, o binary.ByteOrder, at uint32) image.Image {
	var w, h, kind, options, fill uint32 = 0, 0, 0, 0, 1
	var where, sizes []uint32
	white := true
	list := func(e []byte) (out []uint32) {
		size, n := uint32(4), o.Uint32(e[4:])
		if o.Uint16(e[2:]) == 3 {
			size = 2
		}
		if n > 1<<16 {
			return nil
		}
		from := e[8:12]
		if size*n > 4 {
			v := o.Uint32(e[8:])
			if uint64(v)+uint64(size*n) > uint64(len(b)) {
				return nil
			}
			from = b[v:]
		}
		for i := range n {
			if size == 2 {
				out = append(out, uint32(o.Uint16(from[2*i:])))
			} else {
				out = append(out, o.Uint32(from[4*i:]))
			}
		}
		return
	}
	for i := range int(o.Uint16(b[at:])) {
		e := b[int(at)+2+12*i:]
		l := list(e)
		if len(l) == 0 {
			continue
		}
		switch o.Uint16(e) {
		case 256:
			w = l[0]
		case 257:
			h = l[0]
		case 259:
			kind = l[0]
		case 262:
			white = l[0] == 0
		case 266:
			fill = l[0]
		case 273:
			where = l
		case 279:
			sizes = l
		case 292:
			options = l[0]
		}
	}
	if kind != 3 || len(where) != 1 || len(sizes) != 1 || w < 1 || h < 1 || w > 6000 || h > 40000 || uint64(where[0]) >= uint64(len(b)) {
		return nil
	}
	end := min(uint64(where[0])+uint64(sizes[0]), uint64(len(b)))
	p := unpack(b[where[0]:end], fill == 2, options&1 == 1, int(w), int(h))
	out := image.NewPaletted(image.Rect(0, 0, p.W, p.H), color.Palette{color.White, color.Black})
	for y := range p.H {
		for x := range p.W {
			if p.black(x, y) == white {
				out.Pix[y*out.Stride+x] = 1
			}
		}
	}
	return out
}
