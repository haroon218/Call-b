package qr

import (
	"strings"
	"testing"
)

// read takes the data out of a code again, without repairing anything.
func read(t *testing.T, c *Code) string {
	t.Helper()
	v, n := (c.Size-17)/4, c.Size
	f := 0
	for i := range 6 {
		if c.Dark(8, i) {
			f |= 1 << i
		}
	}
	for i, p := range [][2]int{{8, 7}, {8, 8}, {7, 8}} {
		if c.Dark(p[0], p[1]) {
			f |= 1 << (6 + i)
		}
	}
	for i := 9; i < 15; i++ {
		if c.Dark(14-i, 8) {
			f |= 1 << i
		}
	}
	f ^= 0x5412
	if f>>13 != 0 {
		t.Fatalf("correction level %d", f>>13)
	}
	c.mask(f >> 10 & 7)
	defer c.mask(f >> 10 & 7)
	var raw []byte
	i := 0
	for right := n - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for k := range n {
			for j := range 2 {
				x, y := right-j, k
				if (right+1)&2 == 0 {
					y = n - 1 - k
				}
				if c.fixed[y*n+x] || i >= modules(v)/8*8 {
					continue
				}
				if i%8 == 0 {
					raw = append(raw, 0)
				}
				if c.dark[y*n+x] {
					raw[i/8] |= 1 << (7 - i%8)
				}
				i++
			}
		}
	}
	nb := blocks[v]
	short, long := len(raw)/nb-eccLen[v], len(raw)%nb
	parts, at := make([][]byte, nb), 0
	for i := range short + 1 {
		for b := range nb {
			if i < short || b >= nb-long {
				parts[b] = append(parts[b], raw[at])
				at++
			}
		}
	}
	var d []byte
	for _, p := range parts {
		d = append(d, p...)
	}
	bit := func(from, n int) (x int) {
		for i := from; i < from+n; i++ {
			x = x<<1 | int(d[i/8]>>(7-i%8)&1)
		}
		return
	}
	head := 8
	if v > 9 {
		head = 16
	}
	if bit(0, 4) != 4 {
		t.Fatalf("kind %d", bit(0, 4))
	}
	out := make([]byte, bit(4, head))
	for i := range out {
		out[i] = byte(bit(4+head+8*i, 8))
	}
	return string(out)
}

func TestEverySize(t *testing.T) {
	seen := map[int]bool{}
	for n := 1; n <= 213; n++ {
		text := strings.Repeat("https://panel.example.com/event-door/aB3-", 6)[:n]
		c, err := New(text)
		if err != nil {
			t.Fatal(n, err)
		}
		if seen[c.Size] = true; read(t, c) != text {
			t.Fatalf("%d characters came back wrong", n)
		}
	}
	if len(seen) != 10 {
		t.Errorf("%d sizes", len(seen))
	}
	if _, err := New(strings.Repeat("x", 214)); err == nil {
		t.Error("214 characters fit")
	}
}

// The example of the standard for the corrections of "HELLO WORLD" at 1-M.
func TestCorrections(t *testing.T) {
	got := correct([]byte{32, 91, 11, 120, 209, 114, 220, 77, 67, 64, 236, 17, 236, 17, 236, 17}, 1)[16:]
	for i, w := range []byte{196, 35, 39, 119, 235, 215, 231, 226, 93, 23} {
		if got[i] != w {
			t.Fatal(got)
		}
	}
}
