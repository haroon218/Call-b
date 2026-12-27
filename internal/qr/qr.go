// Package qr makes QR codes (ISO/IEC 18004) for short texts such as links: bytes, medium error correction, up to 213 characters.
package qr

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
)

// For each version from 1 on: how many bytes each block has for corrections, and how many blocks there are.
var (
	eccLen = []int{0, 10, 16, 26, 18, 24, 16, 18, 22, 22, 26}
	blocks = []int{0, 1, 1, 1, 2, 2, 4, 4, 4, 5, 5}
)

// Code is a square of dark and light modules.
type Code struct {
	Size  int
	dark  []bool
	fixed []bool // patterns that are not data
}

func (c *Code) Dark(x, y int) bool {
	return x >= 0 && y >= 0 && x < c.Size && y < c.Size && c.dark[y*c.Size+x]
}

func (c *Code) set(x, y int, d bool) { c.dark[y*c.Size+x], c.fixed[y*c.Size+x] = d, true }

// modules is how many data modules a version has.
func modules(v int) int {
	n := (16*v+128)*v + 64
	if v >= 2 {
		a := v/7 + 2
		n -= (25*a-10)*a - 55
		if v >= 7 {
			n -= 36
		}
	}
	return n
}

func room(v int) int { return modules(v)/8 - eccLen[v]*blocks[v] }

var errLong = errors.New("the text is too long for a QR code")

// New makes the code of a text, as small as possible.
func New(text string) (*Code, error) {
	v, head := 1, 0
	for ; ; v++ {
		if v >= len(eccLen) {
			return nil, errLong
		}
		if head = 8; v > 9 {
			head = 16
		}
		if (4+head+8*len(text)+7)/8 <= room(v) {
			break
		}
	}
	var bits []bool
	put := func(n, size int) {
		for i := size - 1; i >= 0; i-- {
			bits = append(bits, n>>i&1 == 1)
		}
	}
	put(4, 4)
	put(len(text), head)
	for i := range len(text) {
		put(int(text[i]), 8)
	}
	full := room(v) * 8
	put(0, min(4, full-len(bits)))
	put(0, (8-len(bits)%8)%8)
	for pad := 0xEC; len(bits) < full; pad ^= 0xEC ^ 0x11 {
		put(pad, 8)
	}
	data := make([]byte, len(bits)/8)
	for i, b := range bits {
		if b {
			data[i/8] |= 1 << (7 - i%8)
		}
	}
	c := &Code{Size: v*4 + 17}
	c.dark, c.fixed = make([]bool, c.Size*c.Size), make([]bool, c.Size*c.Size)
	c.patterns(v)
	c.fill(correct(data, v))
	best, least := 0, 1<<31
	for m := range 8 {
		c.mask(m)
		c.format(m)
		if p := c.penalty(); p < least {
			best, least = m, p
		}
		c.mask(m) // a second time takes it away
	}
	c.mask(best)
	c.format(best)
	return c, nil
}

func (c *Code) patterns(v int) {
	n := c.Size
	for i := range n {
		c.set(6, i, i%2 == 0)
		c.set(i, 6, i%2 == 0)
	}
	for _, p := range [][2]int{{3, 3}, {n - 4, 3}, {3, n - 4}} {
		for y := -4; y <= 4; y++ {
			for x := -4; x <= 4; x++ {
				if a, b := p[0]+x, p[1]+y; a >= 0 && b >= 0 && a < n && b < n {
					d := max(abs(x), abs(y))
					c.set(a, b, d != 2 && d != 4)
				}
			}
		}
	}
	if v >= 2 {
		k := v/7 + 2
		step := (v*4 + k*2 + 1) / (k*2 - 2) * 2
		at := make([]int, k)
		at[0] = 6
		for i, p := k-1, n-7; i >= 1; i, p = i-1, p-step {
			at[i] = p
		}
		for i := range k {
			for j := range k {
				if i == 0 && j == 0 || i == 0 && j == k-1 || i == k-1 && j == 0 {
					continue
				}
				for y := -2; y <= 2; y++ {
					for x := -2; x <= 2; x++ {
						c.set(at[i]+x, at[j]+y, max(abs(x), abs(y)) != 1)
					}
				}
			}
		}
	}
	c.format(0) // keeps the place free
	if v >= 7 {
		rem := v
		for range 12 {
			rem = rem<<1 ^ rem>>11*0x1F25
		}
		all := v<<12 | rem
		for i := range 18 {
			a, b := n-11+i%3, i/3
			c.set(a, b, all>>i&1 == 1)
			c.set(b, a, all>>i&1 == 1)
		}
	}
}

func (c *Code) format(mask int) {
	d := mask // medium correction is 0
	rem := d
	for range 10 {
		rem = rem<<1 ^ rem>>9*0x537
	}
	all := (d<<10 | rem) ^ 0x5412
	bit := func(i int) bool { return all>>i&1 == 1 }
	for i := range 6 {
		c.set(8, i, bit(i))
	}
	c.set(8, 7, bit(6))
	c.set(8, 8, bit(7))
	c.set(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		c.set(14-i, 8, bit(i))
	}
	for i := range 8 {
		c.set(c.Size-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		c.set(8, c.Size-15+i, bit(i))
	}
	c.set(8, c.Size-8, true)
}

func (c *Code) fill(data []byte) {
	i := 0
	for right := c.Size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for k := range c.Size {
			for j := range 2 {
				x, y := right-j, k
				if (right+1)&2 == 0 {
					y = c.Size - 1 - k
				}
				if !c.fixed[y*c.Size+x] && i < len(data)*8 {
					c.dark[y*c.Size+x] = data[i/8]>>(7-i%8)&1 == 1
					i++
				}
			}
		}
	}
}

func (c *Code) mask(m int) {
	for y := range c.Size {
		for x := range c.Size {
			var on bool
			switch m {
			case 0:
				on = (x+y)%2 == 0
			case 1:
				on = y%2 == 0
			case 2:
				on = x%3 == 0
			case 3:
				on = (x+y)%3 == 0
			case 4:
				on = (x/3+y/2)%2 == 0
			case 5:
				on = x*y%2+x*y%3 == 0
			case 6:
				on = (x*y%2+x*y%3)%2 == 0
			case 7:
				on = ((x+y)%2+x*y%3)%2 == 0
			}
			if i := y*c.Size + x; on && !c.fixed[i] {
				c.dark[i] = !c.dark[i]
			}
		}
	}
}

// penalty says how hard a code is to read; the easiest mask wins.
func (c *Code) penalty() (p int) {
	n, dark := c.Size, 0
	for _, turned := range []bool{false, true} {
		at := func(a, b int) bool {
			if turned {
				return c.dark[a*n+b]
			}
			return c.dark[b*n+a]
		}
		for b := range n {
			run := 1
			for a := 1; a <= n; a++ {
				if a < n && at(a, b) == at(a-1, b) {
					run++
					continue
				}
				if run >= 5 {
					p += run - 2
				}
				run = 1
			}
			for a := 0; a+11 <= n; a++ { // looks like a corner
				w := 0
				for k := range 11 {
					w <<= 1
					if at(a+k, b) {
						w |= 1
					}
				}
				if w == 0b10111010000 || w == 0b00001011101 {
					p += 40
				}
			}
		}
	}
	for y := range n {
		for x := range n {
			d := c.dark[y*n+x]
			if d {
				dark++
			}
			if x > 0 && y > 0 && d == c.dark[y*n+x-1] && d == c.dark[(y-1)*n+x] && d == c.dark[(y-1)*n+x-1] {
				p += 3
			}
		}
	}
	return p + abs(dark*20-n*n*10)/(n*n)*10
}

// correct adds the bytes that repair a dirty code, and mixes the blocks.
func correct(data []byte, v int) []byte {
	nb, el, raw := blocks[v], eccLen[v], modules(v)/8
	short, long := raw/nb-el, raw%nb // the last blocks have one more
	div := make([]byte, el)          // the generator polynomial
	div[el-1] = 1
	root := byte(1)
	for range el {
		for j := range el {
			div[j] = mul(div[j], root)
			if j+1 < el {
				div[j] ^= div[j+1]
			}
		}
		root = mul(root, 2)
	}
	var parts, ecc [][]byte
	for i := range nb {
		n := short
		if i >= nb-long {
			n++
		}
		d := data[:n]
		data = data[n:]
		rem := make([]byte, el)
		for _, b := range d {
			f := b ^ rem[0]
			copy(rem, rem[1:])
			rem[el-1] = 0
			for j := range rem {
				rem[j] ^= mul(div[j], f)
			}
		}
		parts, ecc = append(parts, d), append(ecc, rem)
	}
	out := make([]byte, 0, raw)
	for i := range short + 1 {
		for _, d := range parts {
			if i < len(d) {
				out = append(out, d[i])
			}
		}
	}
	for i := range el {
		for _, e := range ecc {
			out = append(out, e[i])
		}
	}
	return out
}

func mul(x, y byte) byte {
	z := 0
	for i := 7; i >= 0; i-- {
		z = z<<1 ^ z>>7*0x11D
		z ^= int(y>>i&1) * int(x)
	}
	return byte(z)
}

func abs(n int) int { return max(n, -n) }

// PNG draws the code with the white border that readers need. Each module is so many pixels wide.
func (c *Code) PNG(scale int) []byte {
	n := (c.Size + 8) * scale
	m := image.NewPaletted(image.Rect(0, 0, n, n), color.Palette{color.White, color.Black})
	for y := range n {
		for x := range n {
			if c.Dark(x/scale-4, y/scale-4) {
				m.Pix[y*m.Stride+x] = 1
			}
		}
	}
	var b bytes.Buffer
	png.Encode(&b, m)
	return b.Bytes()
}
