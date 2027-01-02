package fax

import (
	"bytes"
	"context"
	"math/bits"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/tiff"

	"github.com/haroon218/call-b/internal/papers"
)

// Every length of a run, and lines of chance, must come back as they were.
func TestThereAndBack(t *testing.T) {
	a := blank(Dots, Dots+3)
	for y := range a.H {
		for x := range min(y, Dots) { // black from the left
			a.set(x, y)
		}
	}
	b, c := blank(Dots, 400), blank(Dots, 3)
	r := rand.New(rand.NewPCG(1, 2))
	for y := range b.H {
		for x := range b.W {
			if r.IntN(1+y/20) == 0 {
				b.set(x, y)
			}
		}
	}
	f := TIFF([]*Page{a, b, c}, true)
	if Count(f) != 3 {
		t.Fatalf("%d pages", Count(f))
	}
	for i, p := range []*Page{a, b, c} {
		m, err := tiff.Decode(bytes.NewReader(Rest(f, i)))
		if err != nil {
			t.Fatalf("page %d: %v", i+1, err)
		}
		if m.Bounds().Dx() != p.W || m.Bounds().Dy() != p.H {
			t.Fatalf("page %d is %v", i+1, m.Bounds())
		}
		for y := range p.H {
			for x := range p.W {
				if v, _, _, _ := m.At(x, y).RGBA(); (v < 0x8000) != p.black(x, y) {
					t.Fatalf("page %d differs at %d,%d", i+1, x, y)
				}
			}
		}
	}
	pdf, n, err := ToPDF(f)
	if err != nil || n != 3 {
		t.Fatalf("%d pages, %v", n, err)
	}
	if _, sizes, err := papers.Clean(pdf); err != nil || len(sizes) != 3 || sizes[1].W < 594 || sizes[1].W > 596 {
		t.Fatalf("%v %v", sizes, err)
	}
}

// How machines send their lines: every second one says only what differs from the one above.
func packed2(p *Page) []byte {
	w := &bitWriter{}
	edges := func(y int) (l []int) {
		for x, black := 0, false; x < p.W; x++ {
			if p.black(x, y) != black {
				l, black = append(l, x), !black
			}
		}
		return
	}
	for y := range p.H {
		w.put(code{1, 12})
		if y%4 == 0 {
			w.put(code{1, 1})
			black, from := false, 0
			for _, x := range append(edges(y), p.W) {
				w.run(x-from, black)
				from, black = x, !black
			}
			continue
		}
		w.put(code{0, 1})
		up, own := edges(y-1), edges(y)
		get := func(l []int, i int) int {
			if i < len(l) {
				return l[i]
			}
			return p.W
		}
		next := func(l []int, a int, black bool) int {
			i := 0
			if black {
				i = 1
			}
			for i < len(l) && l[i] <= a {
				i += 2
			}
			return i
		}
		for a, black := -1, false; a < p.W; {
			i := next(up, a, black)
			b1, b2 := get(up, i), get(up, i+1)
			k := 0
			for k < len(own) && (own[k] <= a && !(a == -1) || (k%2 == 1) != black) {
				k++
			}
			a1, a2 := get(own, k), get(own, k+1)
			switch d := a1 - b1; {
			case b2 < a1:
				w.put(code{1, 4})
				a = b2
			case d >= -3 && d <= 3:
				w.put(map[int]code{0: {1, 1}, 1: {3, 3}, 2: {3, 6}, 3: {3, 7}, -1: {2, 3}, -2: {2, 6}, -3: {2, 7}}[d])
				a, black = a1, !black
			default:
				w.put(code{1, 3})
				w.run(a1-max(a, 0), black)
				w.run(a2-a1, !black)
				a = a2
			}
		}
	}
	for range 6 {
		w.put(code{1, 12})
		w.put(code{1, 1})
	}
	w.end()
	return w.b
}

func TestTwoDimensions(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	p := blank(Dots, 600)
	for y := range p.H {
		for x := range p.W {
			if y > 0 && r.IntN(40) > 0 {
				if p.black(x, y-1) { // like the line above, now and then different
					p.set(x, y)
				}
			} else if r.IntN(3) == 0 {
				p.set(x, y)
			}
		}
	}
	data := packed2(p)
	low := make([]byte, len(data))
	for i, b := range data {
		low[i] = bits.Reverse8(b)
	}
	for _, got := range []*Page{unpack(data, false, true, p.W, p.H), unpack(low, true, true, p.W, p.H), unpack(packed(p), false, false, p.W, p.H)} {
		for y := range p.H {
			if !bytes.Equal(got.Bits[y*216:(y+1)*216], p.Bits[y*216:(y+1)*216]) {
				t.Fatalf("line %d differs", y)
			}
		}
	}
	for range 300 { // noise on the line must cost only some lines, and never the server
		g := bytes.Clone(data)
		for range 5 {
			g[r.IntN(len(g))] ^= byte(1 << r.IntN(8))
		}
		unpack(g[:r.IntN(len(g))], false, true, p.W, p.H)
	}
}

func TestBrokenFiles(t *testing.T) {
	f := TIFF([]*Page{blank(Dots, 50), blank(Dots, 50)}, false)
	for i := range len(f) {
		ToPDF(f[:i])
		g := bytes.Clone(f)
		g[i] ^= 0xff
		if i < 8 || i > len(f)-240 {
			ToPDF(g)
		}
	}
	if _, _, err := ToPDF([]byte("hello, this is no picture")); err == nil {
		t.Fatal("a text is no fax")
	}
	if got := Rest(f, 5); !bytes.Equal(got, f) {
		t.Fatal("more pages than there are")
	}
}

func TestFromPDF(t *testing.T) {
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		t.Skip("pdftoppm is missing")
	}
	d := fpdf.New("P", "mm", "A4", "")
	d.SetFont("Helvetica", "B", 30)
	d.AddPage()
	d.Rect(20, 20, 100, 10, "F")
	d.Text(20, 60, "Hello fax")
	d.AddPageFormat("L", fpdf.SizeType{Wd: 297, Ht: 210})
	d.Rect(0, 0, 148.5, 210, "F") // the left half is black
	d.AddPageFormat("P", fpdf.SizeType{Wd: 420, Ht: 594})
	d.Text(20, 60, "A2")
	var w bytes.Buffer
	if err := d.Output(&w); err != nil {
		t.Fatal(err)
	}
	pdf, sizes, err := papers.Clean(w.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	for _, fine := range []bool{true, false} {
		l, err := FromPDF(context.Background(), pdf, sizes, fine)
		if err != nil || len(l) != 3 {
			t.Fatal(len(l), err)
		}
		h := map[bool]int{true: 2292, false: 1146}[fine]
		for i, p := range l {
			if p.W != Dots || p.H < h-3 || p.H > h+3 {
				t.Fatalf("page %d is %d x %d", i+1, p.W, p.H)
			}
		}
		if !l[0].black(21+600, h*25/297) || l[0].black(21+1200, h*25/297) {
			t.Fatal("the bar is not where it belongs")
		}
		if top, bottom := l[1].black(864, h/4), l[1].black(864, h*3/4); top == bottom {
			t.Fatal("the wide page is not turned")
		}
		if os.Getenv("KEEP") != "" {
			os.WriteFile(filepath.Join(os.Getenv("KEEP"), "fax.tif"), TIFF(l, fine), 0o644)
		}
	}
}
